package execenv

import "strings"

// Agent questions (MUL-7067): an agent that needs a person's decision posts a
// structured question with `multica issue question ask` and ends its turn;
// the answer arrives as that person's reply and starts the next run. The
// guidance is written only for issue tasks on a server that takes questions
// (ctx.AgentQuestionsEnabled, from the claim), a server-wide fact that is
// stable across a session's runs, so it keeps the brief byte-identical run to
// run.

const askQuestionCommandLine = "- `multica issue question ask <issue-id> --file <questions.json> [--content-file <path>] [--parent <comment-id>]`. See `--help` for JSON.\n"

func askQuestionsInBrief(ctx TaskContextForEnv) bool {
	return ctx.AgentQuestionsEnabled && classifyTask(ctx) == kindIssue
}

func writeAskingForDecision(b *strings.Builder) {
	b.WriteString("### Asking for a decision\n\n")
	b.WriteString("Ask at requested checkpoints or for key human decisions no evidence or safe, reversible default settles.\n\n")
	b.WriteString("One card per thread. Use the same `--parent` and local JSON (1–4 questions, 2–6 options each, impacts and recommendation).\n")
	b.WriteString("A posted question IS your reply for that thread. For decisions it replaces the `blocked` route. Stop without another comment, status change, poll or guess.\n")
	b.WriteString("The reply starts a new turn. Use its choices without reasking.\n\n")
}
