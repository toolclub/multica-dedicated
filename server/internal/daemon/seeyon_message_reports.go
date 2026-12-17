package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	messageReportQueueMaxBytes = 64 << 20
	messageReportBatchMaxBytes = 8 << 20
)

// Message history has a separate bounded outbox so a large transcript cannot
// overwrite or consume the only durable terminal result. Capacity failures are
// explicit sequence-gap diagnostics, never a claim of successful delivery.
func newMessageReportStore(cfg Config) *terminalReportStore {
	s := newTerminalReportStore(cfg)
	if s != nil {
		s.root = filepath.Join(cfg.WorkspacesRoot, ".pending-message-reports", "v1")
		s.dir = filepath.Join(s.root, s.namespace)
		s.maxBytes = messageReportQueueMaxBytes
	}
	return s
}

func (d *Daemon) reportTaskMessages(ctx context.Context, taskID string, messages []TaskMessageData, flushInterval time.Duration) (time.Duration, error) {
	if len(messages) == 0 {
		return 0, nil
	}
	report := terminalTaskReport{kind: terminalTaskReportMessages, taskID: taskID}
	if receipt, ok := ctx.Value(executionReceiptContextKey{}).(executionReceipt); ok {
		report.receipt = receipt
	} else if value, ok := d.client.taskReceipts.Load(taskID); ok {
		report.receipt = value.(executionReceipt)
	}
	messages = append([]TaskMessageData(nil), messages...)
	for i := range messages {
		if messages[i].IdempotencyKey != "" {
			continue
		}
		if report.receipt.Dispatch != "" {
			messages[i].IdempotencyKey = fmt.Sprintf("daemon-dispatch:%s:%d", report.receipt.Dispatch, messages[i].Seq)
		} else {
			messages[i].IdempotencyKey = fmt.Sprintf("daemon-event:%s:%d", messages[i].CreatedAt.UTC().Format(time.RFC3339Nano), messages[i].Seq)
		}
	}
	body, err := json.Marshal(messages)
	if err != nil {
		return 0, err
	}
	if len(body) > messageReportBatchMaxBytes {
		return 0, fmt.Errorf("execution message sequence gap %d-%d: batch exceeds %d bytes", messages[0].Seq, messages[len(messages)-1].Seq, messageReportBatchMaxBytes)
	}
	report.output = string(body)
	if d.messageReports == nil {
		return d.client.ReportTaskMessages(withExecutionReceipt(ctx, report.receipt), taskID, messages, flushInterval)
	}
	if err := d.messageReports.enqueue(report); err != nil {
		// Disk/capacity failure must remain distinguishable even if a healthy
		// server accepts the direct batch: no restart durability was obtained.
		next, sendErr := d.sendMessageReport(ctx, report, flushInterval)
		if sendErr != nil {
			return 0, errors.Join(err, sendErr)
		}
		return next, fmt.Errorf("message batch delivered without local durability: %w", err)
	}
	item := pendingTerminalTaskReport{fileName: terminalReportFileNameFor(report), report: report}
	next, err := d.deliverMessageReport(ctx, item, flushInterval)
	if err != nil {
		d.signalTerminalReportReplay()
	}
	return next, err
}

// A bounded pass lets a large backlog drain without monopolizing recovery.
// Batch delivery is independently serialized; healthy live tasks never wait
// behind another task's failed network request.
func (d *Daemon) flushMessageReportsForTask(ctx context.Context, taskID string) error {
	if d.messageReports == nil {
		return nil
	}
	items, listErr := d.messageReports.list()
	var errs []error
	if listErr != nil {
		// Unreadable history cannot be attributed to this task. Preserve and
		// diagnose it without blocking every unrelated completed outcome. The
		// terminal outbox itself still fails closed on unreadable outcomes.
		d.logger.Error("execution message queue contains unreadable history", "error", listErr)
		if taskID == "" {
			errs = append(errs, listErr)
		}
	}
	processed := 0
	start := 0
	if taskID == "" && len(items) > 0 {
		// Rotate bounded global passes so retained rejected batches cannot
		// permanently occupy the first 32 positions ahead of healthy tasks.
		start = int((d.messageReplayOffset.Add(32) - 32) % uint64(len(items)))
	}
	for i := range items {
		item := items[(start+i)%len(items)]
		if taskID != "" && item.report.taskID != taskID {
			continue
		}
		if item.report.kind != terminalTaskReportMessages {
			errs = append(errs, errors.New("unexpected record in message report queue"))
			continue
		}
		if ctx.Err() != nil {
			return errors.Join(append(errs, ctx.Err())...)
		}
		if processed >= 32 {
			errs = append(errs, errors.New("message replay batch limit reached; more batches remain queued"))
			break
		}
		processed++
		if _, err := d.deliverMessageReport(ctx, item, 0); err != nil {
			errs = append(errs, fmt.Errorf("message batch remains queued for %s: %w", item.report.taskID, err))
			if _, permanent := terminalReportPermanentRejection(err); permanent {
				// A task-specific rejection is not an endpoint outage. Other
				// tasks can still deliver their history in this bounded pass.
				continue
			}
			// A failed endpoint should not receive another request for every
			// queued batch in this pass; the bounded outer backoff owns retry.
			return errors.Join(errs...)
		}
	}
	return errors.Join(errs...)
}

func (d *Daemon) deliverMessageReport(ctx context.Context, item pendingTerminalTaskReport, flushInterval time.Duration) (time.Duration, error) {
	release, ok := d.beginTerminalReportDelivery("messages:" + item.fileName)
	if !ok {
		return 0, errors.New("message batch delivery is already in flight")
	}
	defer release()
	// A replay pass may have listed this file before the live flush
	// acknowledged it. Check under the same per-file delivery guard.
	if _, err := os.Stat(filepath.Join(d.messageReports.dir, item.fileName)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	next, err := d.sendMessageReport(ctx, item.report, flushInterval)
	if err != nil {
		return 0, err
	}
	return next, d.messageReports.acknowledge(item)
}

func (d *Daemon) sendMessageReport(ctx context.Context, report terminalTaskReport, flushInterval time.Duration) (time.Duration, error) {
	ctx = withExecutionReceipt(ctx, report.receipt)
	if d.terminalReportSend != nil {
		return 0, d.terminalReportSend(ctx, report, nil)
	}
	var messages []TaskMessageData
	if err := json.Unmarshal([]byte(report.output), &messages); err != nil {
		return 0, err
	}
	return d.client.ReportTaskMessages(ctx, report.taskID, messages, flushInterval)
}
