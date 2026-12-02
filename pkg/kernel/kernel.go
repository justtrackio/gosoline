package kernel

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/justtrackio/gosoline/pkg/appctx"
	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/coffin"
	"github.com/justtrackio/gosoline/pkg/conc"
	"github.com/justtrackio/gosoline/pkg/log"
	"golang.org/x/sys/unix"
)

const (
	ExitCodeOk           = 0
	ExitCodeErr          = 1
	ExitCodeNothingToRun = 10
	ExitCodeNoForeground = 11
	ExitCodeForced       = 12
)

type ExitHandler func(code int)

type Settings struct {
	KillTimeout time.Duration       `cfg:"kill_timeout" default:"30s"`
	HealthCheck HealthCheckSettings `cfg:"health_check"`
}

//go:generate go run github.com/vektra/mockery/v2 --name Kernel
type Kernel interface {
	HealthCheck() HealthCheckResult
	Running() <-chan struct{}
	Run()
	Stop(reason string)
}

type kernelOption func(k *kernel)

type kernel struct {
	ctx        context.Context
	clock      clock.Clock
	logger     log.Logger
	rootLogger log.GosoLogger

	middlewareCtx    context.Context
	middlewareCancel func()
	middlewares      []Middleware

	stages            stages
	running           chan struct{}
	stopping          chan struct{}
	stopped           conc.SignalOnce
	stopOnce          sync.Once
	foregroundModules int32

	killTimeout     time.Duration
	killOnce        sync.Once
	exitCode        int32
	exitOnce        sync.Once
	exitHandlerOnce sync.Once
	exitHandler     ExitHandler

	shutdownHandlers []ShutdownHandler
}

func newKernel(ctx context.Context, config cfg.Config, logger log.GosoLogger) (*kernel, error) {
	var err error
	var settings Settings

	if settings, err = readSettings(config); err != nil {
		return nil, fmt.Errorf("failed to read kernel settings: %w", err)
	}

	k := &kernel{
		logger:     logger.WithChannel("kernel"),
		rootLogger: logger,
		clock:      clock.NewRealClock(),

		ctx:      ctx,
		running:  make(chan struct{}),
		stopping: make(chan struct{}),
		stopped:  conc.NewSignalOnce(),

		killTimeout: settings.KillTimeout,
		exitCode:    ExitCodeErr,
		exitHandler: os.Exit,
	}

	_, err = appctx.Provide(ctx, healthCheckerKey, func() (HealthChecker, error) {
		return k.HealthCheck, nil
	})

	return k, err
}

// Run will boot and run the modules added to the kernel.
// By default, os.Exit will get called if an error occurs or after the modules have stopped running,
// which means that there will be no return out of this call.
func (k *kernel) Run() {
	defer k.exit()
	defer func() {
		if err := coffin.ResolveRecovery(recover()); err != nil {
			k.logger.Error(k.ctx, "failed to run kernel: %w", err)
			k.setExitCode(ExitCodeErr)
		}
	}()

	startedAt := k.clock.Now()
	k.logger.Info(k.ctx, "starting kernel")
	k.foregroundModules = k.stages.countForegroundModules()
	k.signalOnceAllStagesDone()

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, unix.SIGTERM, unix.SIGINT)
	defer func() {
		// stop receiving signals on that channel and close it to avoid leaking a go routine
		signal.Stop(sig)
		close(sig)
	}()

	go func() {
		if receivedSignal, ok := <-sig; ok {
			reason := fmt.Sprintf("signal %s", receivedSignal.String())
			k.Stop(reason)
		}

		// debounce double signals by a second to make sure we should really kill the app
		killAfter := k.clock.Now().Add(time.Second)

		for range sig {
			if k.clock.Now().Before(killAfter) {
				continue
			}

			k.logger.Warn(k.ctx, "kernel is being forcefully exited")
			k.forceExit()

			break
		}
	}()

	runHandler := func(ctx context.Context) {
		runErr := k.runStages()
		if runErr != nil {
			reason := fmt.Sprintf("error during running all stages: %s", runErr)
			k.Stop(reason)
		}

		took := k.clock.Since(startedAt)
		k.logger.Info(k.ctx, "kernel up and running after %s", took)
		close(k.running)

		<-k.waitAllStagesDone().Channel()
		k.Stop("context done")
		<-k.stopped.Channel()

		if !k.hasErrors(runErr) {
			k.setExitCode(ExitCodeOk)
		}
	}

	for _, middleware := range slices.Backward(k.middlewares) {
		runHandler = middleware(runHandler)
	}

	runHandler(k.middlewareCtx)
}

func (k *kernel) hasErrors(runErr error) bool {
	if runErr != nil && !errors.Is(runErr, ErrKernelStopping) {
		return true
	}

	for _, stage := range k.stages {
		if stage.err != nil && !errors.Is(stage.err, ErrKernelStopping) {
			return true
		}
	}

	return false
}

func (k *kernel) Stop(reason string) {
	k.stopOnce.Do(func() {
		close(k.stopping)

		go func() {
			k.logger.Info(k.ctx, "stopping kernel due to: %s", reason)
			indices := k.stages.getIndices()

			for _, stageIndex := range slices.Backward(indices) {
				k.logger.Info(k.ctx, "stopping stage %d", stageIndex)

				k.stages[stageIndex].stopWait()

				k.logger.Info(k.ctx, "stopped stage %d", stageIndex)
			}

			k.middlewareCancel()
		}()
	})

	k.killIfNotStopped()
}

func (k *kernel) Running() <-chan struct{} {
	return k.running
}

func (k *kernel) HealthCheck() HealthCheckResult {
	result := make(HealthCheckResult, 0, len(k.stages))

	for _, stageIndex := range k.stages.getIndices() {
		stageResult := k.stages[stageIndex].healthcheck()
		result = append(result, stageResult...)
	}

	slices.SortFunc(result, func(a ModuleHealthCheckResult, b ModuleHealthCheckResult) int {
		return cmp.Compare(a.StageIndex, b.StageIndex)
	})

	if !result.IsHealthy() && k.isRunning() && !k.isStopping() {
		k.reportFailedHealthcheck(result)
	}

	return result
}

func (k *kernel) isRunning() bool {
	select {
	case <-k.running:
		return true
	default:
		return false
	}
}

func (k *kernel) isStopping() bool {
	select {
	case <-k.stopping:
		return true
	default:
		return false
	}
}

func (k *kernel) reportFailedHealthcheck(result HealthCheckResult) {
	unhealthy := result.GetUnhealthyNames()

	buf := make([]byte, 1<<20)
	written := runtime.Stack(buf, true)
	buf = buf[:written]

	k.logger.Error(k.ctx, "healthcheck failed, unhealthy modules: %s\n%s", unhealthy, string(buf))
}

func (k *kernel) killIfNotStopped() {
	k.killOnce.Do(func() {
		go func() {
			timer := time.NewTimer(k.killTimeout)
			defer timer.Stop()

			select {
			case <-timer.C:
				err := fmt.Errorf("kernel was not able to shutdown in %v", k.killTimeout)
				k.logger.Error(k.ctx, "kernel shutdown seems to be blocking.. exiting...: %w", err)

				k.forceExit()
			case <-k.stopped.Channel():
				return
			}
		}()
	})
}

func (k *kernel) forceExit() {
	// we don't need to iterate in order, but doing so is much nicer, so let's do it
	for _, stageIndex := range k.stages.getIndices() {
		s := k.stages[stageIndex]
		for name, ms := range s.modules.modules {
			if atomic.LoadInt32(&ms.isRunning) != 0 {
				k.logger.Info(k.ctx, "module in stage %d blocking the shutdown: %s", stageIndex, name)
			}
		}
	}

	// Keep the forced code sticky for the concurrently running graceful exit path.
	atomic.StoreInt32(&k.exitCode, ExitCodeForced)
	k.callExitHandler(ExitCodeForced)
}

func (k *kernel) exit() {
	k.exitOnce.Do(func() {
		exitCode := atomic.LoadInt32(&k.exitCode)
		k.logger.Info(k.ctx, "leaving kernel with exit code %d", int(exitCode))

		shutdownCtx := context.WithoutCancel(k.ctx)
		shutdownCtx, cancel := context.WithTimeout(shutdownCtx, k.killTimeout)
		defer cancel()

		for _, handler := range k.shutdownHandlers {
			if err := handler.Shutdown(shutdownCtx); err != nil {
				k.logger.Warn(k.ctx, "shutdown handler completed with errors: %s", err)
			}
		}

		if err := k.rootLogger.Close(shutdownCtx); err != nil {
			fmt.Printf("close logger completed with errors: %s\n", err)

			k.setExitCode(ExitCodeErr)
			exitCode = atomic.LoadInt32(&k.exitCode)
		}

		k.callExitHandler(int(exitCode))
	})
}

func (k *kernel) callExitHandler(code int) {
	k.exitHandlerOnce.Do(func() {
		k.exitHandler(code)
	})
}

func (k *kernel) setExitCode(code int32) {
	// Retry concurrent updates while keeping a forced exit from being overwritten.
	for {
		current := atomic.LoadInt32(&k.exitCode)
		if current == ExitCodeForced || atomic.CompareAndSwapInt32(&k.exitCode, current, code) {
			return
		}
	}
}

func (k *kernel) runStages() error {
	for _, stageIndex := range k.stages.getIndices() {
		if k.isStopping() || k.ctx.Err() != nil {
			return ErrKernelStopping
		}

		if err := k.stages[stageIndex].run(k); err != nil {
			return fmt.Errorf("can not run stage %d: %w", stageIndex, err)
		}

		k.logger.Info(k.ctx, "stage %d up and running with %d modules", stageIndex, k.stages[stageIndex].len())
	}

	return nil
}

func (k *kernel) runModule(ctx context.Context, name string, ms *moduleState) (moduleErr error) {
	defer k.logger.Info(ctx, "stopped %s module %s", ms.config.GetType(), name)

	k.logger.Info(ctx, "running %s module %s in stage %d", ms.config.GetType(), name, ms.config.stage)

	atomic.StoreInt32(&ms.isRunning, 1)

	defer func(ms *moduleState) {
		// recover any crash from the module - if we let the coffin handle this,
		// this is already too late because we might have killed the kernel and
		// swallowed the error
		if panicErr := coffin.ResolveRecovery(recover()); panicErr != nil {
			ms.err = panicErr
		}

		if ms.err != nil {
			k.logger.Error(ctx, "error running %s module %s: %w", ms.config.GetType(), name, ms.err)
		}

		atomic.StoreInt32(&ms.isRunning, 0)
		if ms.config.essential {
			k.essentialModuleExited(name, ms.err)
		} else if !ms.config.background {
			k.foregroundModuleExited(ms.err)
		}

		// make sure we are returning the correct error to our caller
		moduleErr = ms.err
	}(ms)

	ms.err = ms.module.Run(ctx)

	return ms.err
}

// [Note] Stopping the kernel
//
// When stopping the kernel, we kill the coffin for each stage. We have to be careful
// not to introduce a race at that point between killing the coffin of each stage with
// the error that the kernel is stopping and the module exiting with an error. If a
// module returned an error, we had a race condition in the past where we would stop
// the kernel (which would spawn a go routine to kill the coffin of each stage with
// ErrKernelStopping) and the function running the module returning the error back to
// the coffin. If the function returned first, the coffin would carry the correct error,
// but there was a small chance of the kernel stopping causing the coffin to get killed
// first and setting the wrong error on the coffin, swallowing the actual error.
//
// Thus, you must not stop the kernel if you know that a module will return an error.

func (k *kernel) essentialModuleExited(name string, moduleErr error) {
	// See [Note] Stopping the kernel
	if moduleErr != nil {
		return
	}

	// actually we would need to decrement k.foregroundModules here, too
	// however, as we are stopping in any case, we don't have to
	reason := fmt.Sprintf("the essential module [%s] has stopped running", name)
	k.Stop(reason)
}

func (k *kernel) foregroundModuleExited(moduleErr error) {
	remaining := atomic.AddInt32(&k.foregroundModules, -1)

	// See [Note] Stopping the kernel
	if remaining == 0 && moduleErr == nil {
		k.Stop("no more foreground modules in running state")
	}
}

func (k *kernel) signalOnceAllStagesDone() {
	go func() {
		// we don't need to iterate in order, we just need to block until everything is done
		for _, s := range k.stages {
			<-s.terminated.Channel()
		}

		k.stopped.Signal()
	}()
}

func (k *kernel) waitAllStagesDone() conc.SignalOnce {
	done := conc.NewSignalOnce()
	go func() {
		for _, s := range k.stages {
			<-s.ctx.Done()
		}

		done.Signal()
	}()

	return done
}

func readSettings(config cfg.Config) (Settings, error) {
	var err error
	var settings Settings

	if settings, err = cfg.GetSettings[Settings](config, "kernel"); err != nil {
		return Settings{}, fmt.Errorf("failed to unmarshal kernel settings: %w", err)
	}

	return settings, nil
}
