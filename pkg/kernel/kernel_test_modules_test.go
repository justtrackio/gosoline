package kernel_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/justtrackio/gosoline/pkg/coffin"
	"github.com/justtrackio/gosoline/pkg/kernel"
	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/unix"
)

type FunctionModule func(ctx context.Context) error

func newNormalModule() kernel.Module {
	return FunctionModule(func(ctx context.Context) error {
		<-ctx.Done()

		return nil
	})
}

func newServiceModule(serviceChannel chan int) kernel.Module {
	return FunctionModule(func(ctx context.Context) error {
		processed := 0

		for {
			select {
			case <-ctx.Done():
				return nil
			case <-serviceChannel:
				processed++
				if processed > 3 {
					return fmt.Errorf("random fail")
				}
			}
		}
	})
}

func newHangingModule(serviceChannel chan int) kernel.Module {
	return FunctionModule(func(ctx context.Context) error {
		n := 0
		for {
			select {
			case <-ctx.Done():
				return nil
			case serviceChannel <- n:
				n++
			}
		}
	})
}

func (m FunctionModule) Run(ctx context.Context) error { return m(ctx) }

type fakeModule struct{}

func (m *fakeModule) Run(_ context.Context) error { return nil }

type realModule struct {
	t *testing.T
}

func (m *realModule) Run(ctx context.Context) error {
	cfn, cfnCtx := coffin.WithContext(ctx)
	cfn.GoWithContext(cfnCtx, func(ctx context.Context) error {
		ticker := time.NewTicker(time.Millisecond * 2)
		defer ticker.Stop()
		counter := 0

		for {
			select {
			case <-ticker.C:
				counter++
				if counter == 3 {
					err := unix.Kill(unix.Getpid(), unix.SIGTERM)
					assert.NoError(m.t, err)
				}
			case <-ctx.Done():
				return nil
			}
		}
	})

	err := cfn.Wait()
	if !errors.Is(err, context.Canceled) {
		assert.NoError(m.t, err)
	}

	return err
}

type fastExitModule struct {
	kernel.BackgroundModule
}

func (f *fastExitModule) Run(_ context.Context) error { return nil }

type slowExitModule struct {
	fastExitModule
	kernel.ForegroundModule
	stop func()
}

func (s *slowExitModule) Run(_ context.Context) error {
	s.stop()

	return nil
}
