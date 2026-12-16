// figma-probe is an opt-in validation command, separate from the production daemon.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/multica-ai/multica/server/internal/seeyon/agentapps"
	appcatalog "github.com/multica-ai/multica/server/internal/seeyon/agentapps/catalog"
)

func main() {
	register := flag.Bool("register", false, "attempt dynamic registration using Multica's identity")
	callback := flag.String("callback", "http://127.0.0.1:18930/oauth/callback", "loopback OAuth callback")
	skillsRoot := flag.String("skills-root", "", "inspect a pinned official checkout's skills directory")
	flag.Parse()
	if *skillsRoot != "" {
		skills, err := agentapps.LoadSkillResources(*skillsRoot)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"expected_source_revision": appcatalog.Figma().Revision, "skills": skills})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	metadata, err := agentapps.DiscoverFigma(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "OAuth discovery failed:", err)
		os.Exit(1)
	}
	report := map[string]any{
		"application": appcatalog.Figma(), "discovery": "passed",
		"authorization_endpoint": metadata.AuthorizationEndpoint,
		"registration_endpoint":  metadata.RegistrationEndpoint,
		"token_auth_methods":     metadata.TokenAuthMethods,
		"registration":           "not_attempted", "authorization": "not_attempted",
	}
	if *register {
		_, err := agentapps.RegisterFigma(ctx, metadata, *callback)
		if err != nil {
			report["registration"] = "failed"
			var admission *agentapps.AdmissionError
			if errors.As(err, &admission) {
				report["registration"] = "rejected"
			}
			report["reason"] = err.Error()
		} else {
			// The initial admission probe deliberately does not retain secrets.
			report["registration"] = "passed"
			report["next_step"] = "user consent and token exchange remain unverified; admission-only mode does not retain client credentials"
		}
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		os.Exit(1)
	}
	if report["registration"] == "rejected" || report["registration"] == "failed" {
		os.Exit(2)
	}
}
