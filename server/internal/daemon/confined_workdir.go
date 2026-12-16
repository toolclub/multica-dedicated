package daemon

import (
	"errors"

	"github.com/multica-ai/multica/server/internal/seeyon/confinedworkdir"
	"github.com/multica-ai/multica/server/internal/seeyon/confinedworkdir/fsjail"
)

// taskConfinement is set only when the agent has a confined workdir.
// seeyon: the rules live in internal/seeyon/confinedworkdir.
type taskConfinement struct {
	Root string
}

func resolveTaskConfinement(task Task, assignment *localDirectoryAssignment) (*taskConfinement, error) {
	configured := ""
	if task.Agent != nil {
		configured = task.Agent.ConfinedWorkdir
	}
	localAbs, localReal := "", ""
	worktree := false
	if assignment != nil {
		localAbs = assignment.AbsPath
		localReal = assignment.RealPath
		worktree = assignment.UsesWorktree()
	}
	root, err := confinedworkdir.Resolve(configured, localAbs, localReal, worktree)
	if err != nil || root == "" {
		return nil, err
	}
	return &taskConfinement{Root: root}, nil
}

// confinementRejected is the error returned to whoever dispatched the task.
// The path and the specific reason stay in the daemon log so a missing
// directory is not an existence probe for other members.
func confinementRejected(err error) error {
	if err == nil {
		return nil
	}
	return errors.New("限定目录无法使用，任务已拒绝。请让智能体的所有者检查这台电脑上的目录设置。")
}

func (c *taskConfinement) spec(envRoot, credDir, agentExe, sessionStateDir string) *fsjail.Spec {
	if c == nil {
		return nil
	}
	return confinedworkdir.JailSpec(c.Root, envRoot, credDir, agentExe, sessionStateDir)
}
