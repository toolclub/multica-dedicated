package scheduler

import (
	"context"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// JobNameAdminUsageDigest is the canonical audit name for the daily
// platform-usage email. Stable across releases.
const JobNameAdminUsageDigest = "admin_usage_digest"

// UsageDigestMailer is the minimal send surface the digest needs.
// *service.EmailService satisfies it; keeping it an interface means this
// package does not depend on the email service and the handler is testable
// with a fake.
type UsageDigestMailer interface {
	SendHTML(to, subject, htmlBody string) error
}

type adminUsageDigestSummary struct {
	Tasks       int64
	Failures    int64
	RuntimeSecs int64
	CostTicks   int64
	Tokens      int64
	ActiveUsers int64
}

type adminUsageDigestAgent struct {
	Name        string
	RuntimeSecs int64
	Tasks       int64
}

// AdminUsageDigestJob emails super admins a snapshot of the last seven days of
// platform activity once per UTC day. It is registered only when the operator
// opts in (ADMIN_USAGE_DIGEST_ENABLED), so an upgrade never starts mailing
// super admins on its own.
func AdminUsageDigestJob(pool *pgxpool.Pool, mailer UsageDigestMailer, appURL string) JobSpec {
	return JobSpec{
		Name:              JobNameAdminUsageDigest,
		Cadence:           24 * time.Hour,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     25 * time.Hour,
		RunTimeout:        5 * time.Minute,
		StaleTimeout:      10 * time.Minute,
		HeartbeatInterval: time.Minute,
		MaxAttempts:       2,
		RetryBackoff:      []time.Duration{5 * time.Minute},
		Scopes:            StaticScopes(ScopeGlobal),
		Handler:           makeAdminUsageDigestHandler(pool, mailer, appURL),
	}
}

func makeAdminUsageDigestHandler(pool *pgxpool.Pool, mailer UsageDigestMailer, appURL string) Handler {
	return func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		if mailer == nil {
			return HandlerResult{Result: map[string]any{"skipped": "no mailer"}}, nil
		}

		recipients, err := adminUsageDigestRecipients(ctx, pool)
		if err != nil {
			return HandlerResult{}, fmt.Errorf("list super admins: %w", err)
		}
		if len(recipients) == 0 {
			return HandlerResult{Result: map[string]any{"recipients": 0}}, nil
		}

		summary, err := loadAdminUsageDigestSummary(ctx, pool)
		if err != nil {
			return HandlerResult{}, fmt.Errorf("load summary: %w", err)
		}
		agents, err := loadAdminUsageDigestTopAgents(ctx, pool)
		if err != nil {
			return HandlerResult{}, fmt.Errorf("load top agents: %w", err)
		}

		subject, body := buildAdminUsageDigest(appURL, summary, agents)

		var firstErr error
		sent := 0
		for _, to := range recipients {
			if in.Heartbeat != nil {
				_ = in.Heartbeat(ctx)
			}
			if err := mailer.SendHTML(to, subject, body); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			sent++
		}

		result := map[string]any{"recipients": len(recipients), "sent": sent}
		if firstErr != nil {
			return HandlerResult{RowsAffected: int64(sent), Result: result}, fmt.Errorf("send digest: %w", firstErr)
		}
		return HandlerResult{RowsAffected: int64(sent), Result: result}, nil
	}
}

func adminUsageDigestRecipients(ctx context.Context, pool *pgxpool.Pool) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT email
		  FROM "user"
		 WHERE is_super_admin = true
		   AND COALESCE(email, '') <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		out = append(out, email)
	}
	return out, rows.Err()
}

func loadAdminUsageDigestSummary(ctx context.Context, pool *pgxpool.Pool) (adminUsageDigestSummary, error) {
	// One row of scalar subqueries keeps this to a single round trip and avoids
	// the handler package's larger payload.
	const query = `
	SELECT
	  (SELECT COUNT(*) FROM agent_task_queue
	     WHERE status IN ('completed', 'failed', 'cancelled')
	       AND started_at IS NOT NULL AND completed_at IS NOT NULL
	       AND completed_at >= now() - interval '7 days')::bigint,
	  (SELECT COUNT(*) FROM agent_task_queue
	     WHERE status = 'failed' AND completed_at IS NOT NULL
	       AND completed_at >= now() - interval '7 days')::bigint,
	  (SELECT COALESCE(SUM(EXTRACT(EPOCH FROM (completed_at - started_at))), 0)::bigint
	     FROM agent_task_queue
	     WHERE status IN ('completed', 'failed', 'cancelled')
	       AND started_at IS NOT NULL AND completed_at IS NOT NULL
	       AND completed_at >= now() - interval '7 days'),
	  (SELECT COALESCE(SUM(cost_usd_ticks), 0)::bigint
	     FROM task_usage_hourly
	     WHERE bucket_hour >= now() - interval '7 days'),
	  (SELECT COALESCE(SUM(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens), 0)::bigint
	     FROM task_usage_hourly
	     WHERE bucket_hour >= now() - interval '7 days'),
	  (SELECT COUNT(DISTINCT user_id) FROM client_usage_daily
	     WHERE activity_date >= CURRENT_DATE - 7)::bigint`

	var out adminUsageDigestSummary
	if err := pool.QueryRow(ctx, query).Scan(
		&out.Tasks, &out.Failures, &out.RuntimeSecs, &out.CostTicks, &out.Tokens, &out.ActiveUsers,
	); err != nil {
		return out, err
	}
	return out, nil
}

func loadAdminUsageDigestTopAgents(ctx context.Context, pool *pgxpool.Pool) ([]adminUsageDigestAgent, error) {
	const query = `
	SELECT a.name,
	       COALESCE(SUM(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at))), 0)::bigint AS secs,
	       COUNT(*)::bigint
	  FROM agent_task_queue atq
	  JOIN agent a ON a.id = atq.agent_id
	 WHERE atq.status IN ('completed', 'failed', 'cancelled')
	   AND atq.started_at IS NOT NULL AND atq.completed_at IS NOT NULL
	   AND atq.completed_at >= now() - interval '7 days'
	 GROUP BY 1
	 ORDER BY secs DESC
	 LIMIT 5`

	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []adminUsageDigestAgent{}
	for rows.Next() {
		var agent adminUsageDigestAgent
		if err := rows.Scan(&agent.Name, &agent.RuntimeSecs, &agent.Tasks); err != nil {
			return nil, err
		}
		out = append(out, agent)
	}
	return out, rows.Err()
}

// buildAdminUsageDigest renders the email. Every interpolated value is escaped;
// the numbers are server-derived so no user HTML can reach the body.
func buildAdminUsageDigest(appURL string, s adminUsageDigestSummary, agents []adminUsageDigestAgent) (string, string) {
	successRate := 0.0
	if s.Tasks > 0 {
		successRate = 1 - float64(s.Failures)/float64(s.Tasks)
	}
	adminURL := strings.TrimSuffix(strings.TrimSpace(appURL), "/")
	if adminURL == "" {
		adminURL = "https://multica.ai"
	}
	adminURL += "/admin"

	var b strings.Builder
	b.WriteString(`<div style="font-family: sans-serif; max-width: 640px; margin: 0 auto;">`)
	b.WriteString(`<h2>Multica 平台用量周报</h2>`)
	b.WriteString(`<p style="color:#666;font-size:14px;">最近 7 天（UTC）</p>`)
	b.WriteString(`<table style="border-collapse:collapse;width:100%;font-size:14px;">`)
	writeDigestRow(&b, "运行次数", fmt.Sprintf("%d", s.Tasks))
	writeDigestRow(&b, "成功率", fmt.Sprintf("%.1f%%", successRate*100))
	writeDigestRow(&b, "失败次数", fmt.Sprintf("%d", s.Failures))
	writeDigestRow(&b, "工作时长", formatDigestDuration(s.RuntimeSecs))
	writeDigestRow(&b, "成本", fmt.Sprintf("$%.2f", float64(s.CostTicks)/1e10))
	writeDigestRow(&b, "Token", fmt.Sprintf("%d", s.Tokens))
	writeDigestRow(&b, "活跃用户", fmt.Sprintf("%d", s.ActiveUsers))
	b.WriteString(`</table>`)

	if len(agents) > 0 {
		b.WriteString(`<h3 style="margin-top:24px;">智能体工作排行榜（按工作时长）</h3>`)
		b.WriteString(`<table style="border-collapse:collapse;width:100%;font-size:14px;">`)
		for _, agent := range agents {
			writeDigestRow(&b, html.EscapeString(agent.Name),
				fmt.Sprintf("%s · %d 次", formatDigestDuration(agent.RuntimeSecs), agent.Tasks))
		}
		b.WriteString(`</table>`)
	}

	b.WriteString(fmt.Sprintf(
		`<p style="margin-top:24px;"><a href="%s" style="display:inline-block;padding:10px 18px;background:#000;color:#fff;text-decoration:none;border-radius:6px;">打开管理后台</a></p>`,
		html.EscapeString(adminURL)))
	b.WriteString(`</div>`)

	return "Multica 平台用量周报", b.String()
}

func writeDigestRow(b *strings.Builder, label, value string) {
	b.WriteString(`<tr>`)
	b.WriteString(fmt.Sprintf(`<td style="padding:6px 0;color:#666;">%s</td>`, label))
	b.WriteString(fmt.Sprintf(`<td style="padding:6px 0;text-align:right;font-variant-numeric:tabular-nums;">%s</td>`, value))
	b.WriteString(`</tr>`)
}

// formatDigestDuration mirrors the admin console's coarse duration format.
func formatDigestDuration(seconds int64) string {
	if seconds <= 0 {
		return "0m"
	}
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	minutes := (seconds % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	return fmt.Sprintf("%dm", minutes)
}
