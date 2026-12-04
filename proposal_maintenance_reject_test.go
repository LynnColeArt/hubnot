package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestMaintenanceRejectSignedCLI(t *testing.T) {
	cli := newBetaContributionCLI(t, runnerAcceptanceBinary(t, true))
	repo := cli.repository()
	cli.hn(repo, true, "init", "--name", "Maintainer")
	actor := cli.actor(repo)
	other := filepath.Join(t.TempDir(), "other")
	cli.git(repo, "worktree", "add", "--quiet", "--detach", other, "HEAD")
	cli.hn(other, true, "init", "--name", "Outsider")
	outsider := cli.actor(other)
	policy := PolicyDocument{Version: policyVersion, Maintainers: []string{actor}, Proposals: ProposalPolicy{RequiredAccepts: 1, RequiredApprovals: 1, TrustedReviewers: []string{outsider}}, Pipelines: map[string]PipelinePolicy{}}
	raw, _ := json.Marshal(policy)
	betaContributionWrite(t, filepath.Join(repo, ".hn/policy.json"), raw, 0600)
	cli.commit(repo, "Policy")
	base := cli.git(repo, "rev-parse", "HEAD")
	cli.commit(repo, "Candidate")
	head := cli.git(repo, "rev-parse", "HEAD")
	open := func() string {
		cli.hn(repo, true, "proposal", "open", "--base", base, "--head", head, "Candidate")
		return cli.latest(repo, actor)
	}
	id := open()
	refs := func() string { return cli.git(repo, "for-each-ref", "--format=%(refname) %(objectname)") }
	refuse := func(dir, proposal, signer, reason, code string) {
		t.Helper()
		before := refs()
		out := cli.hn(dir, false, "proposal", "maintain", proposal, "--action", "reject", "--actor", signer, "--reason", reason, "--json")
		betaContributionContains(t, out, `"code":"`+code+`"`)
		if refs() != before {
			t.Fatal("refused rejection advanced signed refs")
		}
	}
	refuse(repo, id, outsider, "No", "actor_mismatch")
	refuse(other, id, outsider, "No", "permission_denied")
	reject := func() string {
		return cli.hn(repo, true, "proposal", "maintain", id, "--action", "reject", "--actor", actor, "--reason", "Needs repair", "--json")
	}
	var receipt struct {
		OK   bool
		Data struct{ ID string }
	}
	out := reject()
	if json.Unmarshal([]byte(out), &receipt) != nil || !receipt.OK || !validEventID(receipt.Data.ID) {
		t.Fatal(out)
	}
	decisionID := cli.latest(repo, actor)
	if decisionID != receipt.Data.ID {
		t.Fatal("receipt differs from signed decision")
	}
	var event Event
	encoded := cli.git(repo, "show", "refs/hn/actors/"+actor+":event.json")
	if err := json.Unmarshal([]byte(encoded), &event); err != nil {
		t.Fatal(err)
	}
	signature, err := base64.RawStdEncoding.DecodeString(cli.git(repo, "show", "refs/hn/actors/"+actor+":signature"))
	public, keyErr := base64.RawStdEncoding.DecodeString(event.PublicKey)
	if err != nil || keyErr != nil || !ed25519.Verify(public, []byte(encoded), signature) {
		t.Fatal("decision signature failed")
	}
	if event.Kind != "proposal.decision" || event.Subject != id || event.Actor != actor || event.Policy != eventID(raw) || event.Verdict != "reject" || event.Body != "Needs repair" || len(event.Evidence) != 0 {
		t.Fatalf("wrong signed decision: %+v", event)
	}
	before := refs()
	var retry struct{ Data struct{ ID string } }
	if json.Unmarshal([]byte(reject()), &retry) != nil || retry.Data.ID != decisionID || refs() != before {
		t.Fatal("retry appended a new decision")
	}
	refuse(repo, id, actor, "Changed reason", "stale_revision")
	old := open()
	cli.hn(repo, true, "proposal", "revise", old, "--base", base, "--head", head)
	refuse(repo, old, actor, "No", "stale_revision")
}

func TestMaintenanceRejectDiscoveryCLI(t *testing.T) {
	cli := newBetaContributionCLI(t, runnerAcceptanceBinary(t, true))
	var response struct {
		OK   bool
		Data struct {
			Capabilities map[string]struct {
				Version int
				Reject  bool
			}
		}
	}
	out := cli.hn(t.TempDir(), true, "capabilities", "--json")
	if json.Unmarshal([]byte(out), &response) != nil || !response.OK {
		t.Fatal(out)
	}
	cap := response.Data.Capabilities["native.proposal-maintenance"]
	if cap.Version != 1 || !cap.Reject {
		t.Fatal("guarded rejection not advertised", out)
	}
}
