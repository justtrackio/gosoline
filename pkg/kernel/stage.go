package kernel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/justtrackio/gosoline/pkg/cfg"
	"github.com/justtrackio/gosoline/pkg/clock"
	"github.com/justtrackio/gosoline/pkg/coffin"
	"github.com/justtrackio/gosoline/pkg/conc"
	"github.com/justtrackio/gosoline/pkg/exec"
	"github.com/justtrackio/gosoline/pkg/log"
)

var ErrKernelStopping = fmt.Errorf("stopping kernel")

type stage struct {
	cfn                 coffin.Coffin
	ctx                 context.Context
	clk                 clock.Clock
	logger              log.Logger
	index               int
	healthCheckSettings HealthCheckSettings
	err                 error

	running    conc.SignalOnce
	terminated conc.SignalOnce

	modules modules
}

func newStage(ctx context.Context, config cfg.Config, logger log.Logger, index int) (*stage, error) {
	var err error
	var settings Settings

	cfn, ctx := coffin.WithContext(ctx)

	if settings, err = readSettings(config); err != nil {
		return nil, fmt.Errorf("failed to read kernel settings: %w", err)
	}

	return &stage{
		cfn:                 cfn,
		ctx:                 ctx,
		clk:                 clock.NewRealClock(),
		logger:              logger,
		index:               index,
		healthCheckSettings: settings.HealthCheck,

		running:    conc.NewSignalOnce(),
		terminated: conc.NewSignalOnce(),

		modules: modules{
			lck:     conc.NewPoisonedLock(),
			modules: make(map[string]*moduleState),
		},
	}, nil
}

func (s *stage) run(k *kernel) error {
	if err := s.modules.lck.Poison(); err != nil {
		if k.isStopping() {
			return ErrKernelStopping
		}

		return fmt.Errorf("stage was already run: %w", err)
	}

	s.cfn.Go(func() error {
		for name, ms := range s.modules.modules {
			s.cfn.Gof(
				func() error {
					resultErr := k.runModule(s.ctx, name, ms)

					if resultErr != nil {
						k.Stop(fmt.Sprintf("module %s returned with an error", name))
					}

					return resultErr
				},
				"panic during running of module %s",
				name,
			)
		}

		s.running.Signal()

		return nil
	})

	return s.waitUntilHealthy(k)
}

func (s *stage) healthcheck() HealthCheckResult {
	var ok bool
	var err error
	var healthAware HealthCheckedModule

	result := make(HealthCheckResult, 0, len(s.modules.modules))

	for name, ms := range s.modules.modules {
		if healthAware, ok = ms.module.(HealthCheckedModule); !ok {
			continue
		}

		ok, err = func() (ok bool, err error) {
			defer func() {
				if err != nil {
					return
				}

				err = coffin.ResolveRecovery(recover())
			}()

			return healthAware.IsHealthy(s.ctx)
		}()

		result = append(result, ModuleHealthCheckResult{
			StageIndex: s.index,
			Name:       name,
			Healthy:    ok,
			Err:        err,
		})
	}

	return result
}

func (s *stage) waitUntilHealthy(k *kernel) error {
	var result HealthCheckResult

	waitStart := s.clk.Now()
	timeoutTimer := clock.NewRealTimer(s.healthCheckSettings.Timeout)
	sleepTicker := clock.NewRealTicker(s.healthCheckSettings.WaitInterval)

	defer timeoutTimer.Stop()
	defer sleepTicker.Stop()

	for {
		sleepTicker.Stop()
		result = s.healthcheck()

		if result.Err() != nil {
			s.logger.Warn(s.ctx, "errors during health checks in stage %d: %s", s.index, result.Err())
		}

		if result.IsHealthy() {
			return nil
		}

		for _, unhealthy := range result.GetUnhealthy() {
			timeLeft := s.healthCheckSettings.Timeout - s.clk.Since(waitStart)
			s.logger.Info(
				s.ctx,
				"waiting %s for module %s in stage %d to get healthy: time left %s",
				s.healthCheckSettings.WaitInterval,
				unhealthy.Name,
				s.index,
				timeLeft,
			)
		}

		sleepTicker.Reset(s.healthCheckSettings.WaitInterval)

		select {
		case <-timeoutTimer.Chan():
			unhealthyModules := result.GetUnhealthyNames()

			return fmt.Errorf(
				"stage %d was not able to get healthy in %s due to: %s",
				s.index,
				s.healthCheckSettings.Timeout,
				strings.Join(unhealthyModules, ", "),
			)
		// A stage context also ends when all its modules complete successfully.
		// Thus, we must wait on the kernel and not the stage context here:
		case <-k.ctx.Done():
			return ErrKernelStopping
		case <-k.stopping:
			return ErrKernelStopping
		case <-sleepTicker.Chan():
		}
	}
}

func (s *stage) stopWait() {
	// Poison unstarted stages so shutdown does not wait for, or later launch, their modules.
	if err := s.modules.lck.Poison(); err == nil {
		s.running.Signal()
	}

	// we have to wait for the stage to have spawned its modules. Otherwise, we might wait for only a portion of the
	// modules, having modules spawned after we already killed the stage and waited for any errors, swallowing them.
	<-s.running.Channel()

	s.cfn.Kill(ErrKernelStopping)

	// Filter out cancellation errors from the coffin itself
	if err := s.cfn.Wait(); !exec.IsRequestCanceled(err) {
		s.err = err
	}

	// if the stage already failed, we had a race condition in the past. On the one hand, the error wasn't propagated to
	// the coffin/tomb yet, on the other hand, we had spawned a go routine to stop the kernel (which would eventually call
	// this method here). We then tried to pass the error for the module as the kill error, but that also failed to always
	// propagate the error. Thus, we completely ignore the error now if it is not significant and look at the errors of all
	// the modules to see if any of them failed.
	if s.err == nil || errors.Is(s.err, ErrKernelStopping) {
		for _, m := range s.modules.modules {
			if m.err != nil && !errors.Is(m.err, ErrKernelStopping) && !exec.IsRequestCanceled(m.err) {
				s.err = m.err

				break
			}
		}
	}

	if s.err != nil && !errors.Is(s.err, ErrKernelStopping) {
		s.logger.Error(s.ctx, "error during the execution of stage %d: %w", s.index, s.err)
	}

	s.terminated.Signal()
}

func (s *stage) len() int {
	return s.modules.len()
}

type modules struct {
	lck     conc.PoisonedLock
	modules map[string]*moduleState
}

func (m modules) len() int {
	return len(m.modules)
}
