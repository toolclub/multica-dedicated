package agentapps

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type queuedCommand struct {
	envelope  protocol.AgentAppCommandEnvelope
	daemonID  string
	expires   time.Time
	claimed   bool
	completed bool
	result    chan protocol.AgentAppResult
}

// CommandQueue carries short-lived native commands through authenticated daemon
// heartbeats. It never persists OAuth URLs, codes, or provider credentials.
type CommandQueue struct {
	mu       sync.Mutex
	commands map[string]*queuedCommand
}

func NewCommandQueue() *CommandQueue { return &CommandQueue{commands: make(map[string]*queuedCommand)} }

func (q *CommandQueue) Submit(ctx context.Context, daemonID string, command protocol.AgentAppCommand, wake func()) (protocol.AgentAppResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	id := uuid.NewString()
	item := &queuedCommand{envelope: protocol.AgentAppCommandEnvelope{ID: id, Command: command}, daemonID: daemonID, expires: time.Now().Add(25 * time.Second), result: make(chan protocol.AgentAppResult, 1)}
	q.mu.Lock()
	if len(q.commands) >= 256 {
		q.mu.Unlock()
		return protocol.AgentAppResult{}, problem(429, "runtime_busy")
	}
	q.commands[id] = item
	q.mu.Unlock()
	defer func() { q.mu.Lock(); delete(q.commands, id); q.mu.Unlock() }()
	if wake != nil {
		wake()
	}
	select {
	case result := <-item.result:
		return result, nil
	case <-ctx.Done():
		return protocol.AgentAppResult{}, problem(503, "runtime_timeout")
	}
}

func (q *CommandQueue) Pop(runtimeID, daemonID string, allows func(protocol.AgentAppCommand) bool) []protocol.AgentAppCommandEnvelope {
	q.mu.Lock()
	defer q.mu.Unlock()
	var result []protocol.AgentAppCommandEnvelope
	for _, item := range q.commands {
		if item.envelope.Command.RuntimeID != runtimeID || item.daemonID != daemonID || item.claimed || time.Now().After(item.expires) {
			continue
		}
		if allows != nil && !allows(item.envelope.Command) {
			continue
		}
		item.claimed = true
		result = append(result, item.envelope)
		if len(result) == 4 {
			break
		}
	}
	return result
}

func (q *CommandQueue) Scope(id string) (runtimeID, daemonID string, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, ok := q.commands[id]
	if !ok || time.Now().After(item.expires) {
		return "", "", false
	}
	return item.envelope.Command.RuntimeID, item.daemonID, true
}

func (q *CommandQueue) Complete(id, runtimeID, daemonID string, result protocol.AgentAppResult) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, ok := q.commands[id]
	if !ok || !item.claimed || item.completed || time.Now().After(item.expires) || item.envelope.Command.RuntimeID != runtimeID || item.daemonID != daemonID {
		return false
	}
	select {
	case item.result <- result:
		item.completed = true
		return true
	default:
		return false
	}
}

func (q *CommandQueue) HasPending(runtimeID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.commands {
		if item.envelope.Command.RuntimeID == runtimeID && !item.claimed && time.Now().Before(item.expires) {
			return true
		}
	}
	return false
}
