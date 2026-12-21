package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestCommentCredentialConsentOnlyMatchesOriginalScope(t *testing.T) {
	receiver, user := dbid.NewV7(), dbid.NewV7()
	issue := db.Issue{ID: dbid.NewV7(), WorkspaceID: receiver, ProjectID: dbid.NewV7()}
	agent := db.Agent{ID: dbid.NewV7(), WorkspaceID: dbid.NewV7(), RuntimeID: dbid.NewV7(), OwnerID: dbid.NewV7()}
	squad := dbid.NewV7()
	input := db.CommentDeliveryObligation{WorkspaceID: receiver, IssueID: issue.ID, CommentID: dbid.NewV7(), AgentID: agent.ID, ActorID: user, OriginatorUserID: user, ActorType: "member", CommentRevision: 1, CommentContent: "Please review"}
	original := commentCredentialScope{input: input, projectID: issue.ProjectID, squadID: squad}
	input.SeeyonCredentialConsent = original.fingerprint(agent, []string{"B", "A"})
	for _, change := range []string{"none", "actor", "type", "originator", "workspace", "comment", "content", "revision", "task", "agent", "owner", "publisher", "runtime", "squad", "issue", "project", "variables"} {
		t.Run(change, func(t *testing.T) {
			a, c, i, s := agent, input, issue, squad
			keys := []string{"A", "B"}
			switch change {
			case "actor":
				c.ActorID = dbid.NewV7()
			case "type":
				c.ActorType = "agent"
			case "originator":
				c.OriginatorUserID = dbid.NewV7()
			case "workspace":
				i.WorkspaceID = dbid.NewV7()
			case "comment":
				c.CommentID = dbid.NewV7()
			case "content":
				c.CommentContent += " now"
			case "revision":
				c.CommentRevision++
			case "task":
				c.AuthoringTaskID = dbid.NewV7()
			case "agent":
				a.ID = dbid.NewV7()
			case "owner":
				a.OwnerID = dbid.NewV7()
			case "publisher":
				a.WorkspaceID = dbid.NewV7()
			case "runtime":
				a.RuntimeID = dbid.NewV7()
			case "squad":
				s = pgtype.UUID{}
			case "issue":
				i.ID = dbid.NewV7()
			case "project":
				i.ProjectID = dbid.NewV7()
			case "variables":
				keys = append(keys, "C")
			}
			ctx := WithCommentCredentialConsent(WithoutCredentialSharingConfirmation(t.Context()), i, s, c)
			gate := credentialSharingGateStateOf(ctx)
			if gate.exempt || gate.confirmed || gate.comment.matches(i.WorkspaceID, user, a, keys) != (change == "none") {
				t.Fatalf("unexpected consent for %s", change)
			}
		})
	}
}
