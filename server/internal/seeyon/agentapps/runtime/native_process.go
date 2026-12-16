package appsruntime

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/processtree"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// Native npm launchers may leave a credential-writing child after their parent
// exits. Only a completed process-tree cleanup permits credential publication.
type ownedNativeProcess struct {
	done   chan struct{}
	cancel context.CancelFunc
	ctx    context.Context
	err    error
}

func startNativeProcess(ctx context.Context, command *exec.Cmd) *ownedNativeProcess {
	path, args := agent.NativeConnectorInvocation(command.Path, command.Args[1:])
	command.Path = path
	command.Args = append([]string{path}, args...)
	lifetime, cancel := context.WithCancel(ctx)
	process := &ownedNativeProcess{done: make(chan struct{}), cancel: cancel, ctx: lifetime}
	// processtree owns cancellation; exec's default Cancel kills only the leader.
	command.Cancel = nil
	go func() {
		process.err = processtree.Run(lifetime, command, 2*time.Second)
		close(process.done)
	}()
	return process
}

func (process *ownedNativeProcess) Stop() error {
	process.cancel()
	select {
	case <-process.done:
		err := process.err
		var exit *exec.ExitError
		if err == nil || errors.Is(err, context.Cause(process.ctx)) || errors.As(err, &exit) {
			return nil
		}
		return errors.New("native_process_cleanup_failed")
	case <-time.After(8 * time.Second):
		return errors.New("native_process_cleanup_failed")
	}
}
