package windowsnative

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"hubnot/internal/migration"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsPublicLifecycle(t *testing.T) {
	binary := os.Getenv("HN_WINDOWS_BINARY")
	if binary == "" {
		t.Fatal("HN_WINDOWS_BINARY must name the exact supplied executable")
	}
	raw, e := os.ReadFile(binary)
	if e != nil {
		t.Fatal(e)
	}
	digest := sha256.Sum256(raw)
	t.Logf("actual executable sha256:%x", digest)
	expectedVersion := os.Getenv("HN_WINDOWS_EXPECTED_VERSION")
	if expectedVersion != "" {
		metadata, e := os.ReadFile(filepath.Join(filepath.Dir(binary), "BUILD.json"))
		if e != nil {
			t.Fatal(e)
		}
		var build struct {
			Schema   string `json:"schema"`
			Source   string `json:"source_commit"`
			Tree     string `json:"source_tree"`
			Compiler string `json:"compiler"`
			Version  string `json:"version"`
			Target   string `json:"target"`
			Variant  string `json:"variant"`
			Digest   string `json:"executable_sha256"`
		}
		if e = json.Unmarshal(metadata, &build); e != nil {
			t.Fatal(e)
		}
		info, e := buildinfo.ReadFile(binary)
		if e != nil {
			t.Fatal(e)
		}
		settings := map[string]string{}
		for _, setting := range info.Settings {
			settings[setting.Key] = setting.Value
		}
		tags := ""
		if build.Variant == "native-only" {
			tags = "nogithub,noforge"
		}
		if build.Schema != "hn.release-build/1" || build.Source != os.Getenv("HN_WINDOWS_EXPECTED_SOURCE") || build.Tree != os.Getenv("HN_WINDOWS_EXPECTED_TREE") || build.Version != expectedVersion || build.Target != "windows/amd64" || build.Digest != hex.EncodeToString(digest[:]) || build.Compiler != info.GoVersion || settings["GOOS"] != "windows" || settings["GOARCH"] != "amd64" || settings["-tags"] != tags {
			t.Fatalf("package source/compiler/target/tag/byte binding failed: %+v %+v", build, info)
		}
	}

	repo := filepath.Join(t.TempDir(), "repository with spaces")
	if e = os.Mkdir(repo, 0700); e != nil {
		t.Fatal(e)
	}
	env := []string{}
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		if !strings.HasPrefix(k, "GIT_") {
			env = append(env, v)
		}
	}
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	command := func(ok bool, program string, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = repo
		cmd.Env = env
		output, err := cmd.CombinedOutput()
		if ctx.Err() != nil || (err == nil) != ok {
			t.Fatalf("%s %q: %v deadline %v\n%s", program, args, err, ctx.Err(), output)
		}
		t.Logf("%s %q: %s", filepath.Base(program), args, output)
		return output
	}
	git := func(args ...string) string {
		t.Helper()
		return strings.TrimSpace(string(command(true, "git", args...)))
	}
	hn := func(ok bool, args ...string) []byte { t.Helper(); return command(ok, binary, args...) }
	git("init", "--quiet", "--initial-branch=main")
	git("config", "core.longpaths", "true")
	git("config", "user.name", "Windows fixture")
	git("config", "user.email", "windows@hn.invalid")
	git("commit", "--allow-empty", "-qm", "Initial")
	if output := hn(true, "version"); expectedVersion != "" && strings.TrimSpace(string(output)) != expectedVersion {
		t.Fatal("package version mismatch", string(output))
	}
	hn(true, "capabilities", "--json")
	hn(true, "init", "--name", "Windows signer")
	var identity struct{ Data struct{ Actor string } }
	if e = json.Unmarshal(hn(true, "identity", "show", "--json"), &identity); e != nil || len(identity.Data.Actor) != 64 {
		t.Fatal("identity", e)
	}
	actor := identity.Data.Actor
	policy := map[string]any{"version": "hn.policy/0", "maintainers": []string{actor}, "proposals": map[string]any{"requiredApprovals": 0, "requiredAccepts": 1, "trustedReviewers": []string{}, "allowAuthorApproval": false}, "pipelines": map[string]any{"proof": map[string]any{"requiredResults": 1, "trustedRunners": []string{actor}}}, "memory": map[string]any{"trustedActors": []string{actor}, "trustedKinds": []string{"decision"}}}
	encoded, _ := json.Marshal(policy)
	if e = os.MkdirAll(filepath.Join(repo, ".hn"), 0755); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(repo, ".hn", "policy.json"), encoded, 0644); e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Join(repo, ".hn", "pipelines"), 0755); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(repo, ".hn", "pipelines", "proof.json"), []byte(`{"version":"hn.pipeline/0","steps":[{"name":"Git version","command":"git","args":["--version"]}]}`), 0644); e != nil {
		t.Fatal(e)
	}

	git("add", ".")
	git("commit", "-qm", "Policy")
	base := git("rev-parse", "HEAD")
	hn(true, "issue", "open", "--body", "Native Windows signed issue", "Windows résumé 世界")
	if out := hn(true, "issue", "list"); !bytes.Contains(out, []byte("Windows résumé 世界")) {
		t.Fatal("issue text lost", string(out))
	}
	hn(true, "memory", "record", "--kind", "decision", "--at", "HEAD", "--applies", "exact", "--content", "Windows Needle-42 世界", "--json")
	if out := hn(true, "memory", "grep", "--json", "Needle-4[23]"); !bytes.Contains(out, []byte("Windows Needle-42 世界")) {
		t.Fatal("memory lookup lost", string(out))
	}
	git("commit", "--allow-empty", "-qm", "Candidate")
	head := git("rev-parse", "HEAD")
	hn(true, "proposal", "open", "--base", base, "--head", head, "Windows candidate")
	proposalBytes := command(true, "git", "show", "refs/hn/actors/"+actor+":event.json")
	sum := sha256.Sum256(proposalBytes)
	proposal := "sha256:" + hex.EncodeToString(sum[:])
	hn(true, "proposal", "status", proposal, "--json")
	hn(true, "run", "request", proposal, "proof")
	requestBytes := command(true, "git", "show", "refs/hn/actors/"+actor+":event.json")
	requestSum := sha256.Sum256(requestBytes)
	request := "sha256:" + hex.EncodeToString(requestSum[:])
	beforeRun := git("for-each-ref", "--format=%(refname) %(objectname)")
	hn(false, "run", "execute", request, "--backend", "host")
	if beforeRun != git("for-each-ref", "--format=%(refname) %(objectname)") {
		t.Fatal("host refusal signed a result")
	}
	hn(true, "run", "execute", request, "--backend", "host", "--allow-unsafe-host-execution")
	var result struct{ Kind, Outcome string }
	if e = json.Unmarshal(command(true, "git", "show", "refs/hn/actors/"+actor+":event.json"), &result); e != nil || result.Kind != "run.result" || result.Outcome != "passed" {
		t.Fatal("host pipeline result", result, e)
	}

	args := []string{"proposal", "maintain", proposal, "--action", "reject", "--actor", actor, "--reason", "Native Windows regression", "--json"}
	var receipt struct {
		OK   bool
		Data struct{ ID string }
	}
	if e = json.Unmarshal(hn(true, args...), &receipt); e != nil || !receipt.OK || len(receipt.Data.ID) != 71 {
		t.Fatal("rejection receipt", e)
	}
	decisionBytes := command(true, "git", "show", "refs/hn/actors/"+actor+":event.json")
	var decision struct {
		Kind, Actor, Subject, Policy, Body, Verdict, PublicKey string
		Evidence                                               []string
	}
	if e = json.Unmarshal(decisionBytes, &decision); e != nil {
		t.Fatal(e)
	}
	public, e := base64.RawStdEncoding.DecodeString(decision.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	sig, e := base64.RawStdEncoding.DecodeString(git("show", "refs/hn/actors/"+actor+":signature"))
	if e != nil || !ed25519.Verify(public, decisionBytes, sig) {
		t.Fatal("decision signature", e)
	}
	policySum := sha256.Sum256(encoded)
	if decision.Kind != "proposal.decision" || decision.Subject != proposal || decision.Actor != actor || decision.Policy != "sha256:"+hex.EncodeToString(policySum[:]) || decision.Verdict != "reject" || decision.Body != "Native Windows regression" || len(decision.Evidence) != 0 {
		t.Fatalf("incorrect decision %+v", decision)
	}
	before := git("for-each-ref", "--format=%(refname) %(objectname)")
	var retry struct{ Data struct{ ID string } }
	if e = json.Unmarshal(hn(true, args...), &retry); e != nil || retry.Data.ID != receipt.Data.ID {
		t.Fatal("retry receipt differs", e)
	}
	if before != git("for-each-ref", "--format=%(refname) %(objectname)") {
		t.Fatal("retry appended a signed fact")
	}
	args[len(args)-2] = "Changed reason"
	hn(false, args...)
	if before != git("for-each-ref", "--format=%(refname) %(objectname)") {
		t.Fatal("refusal appended a signed fact")
	}
	// A second clone receives the signed facts through real Git for Windows.
	remote := filepath.Join(t.TempDir(), "remote.git")
	git("init", "--bare", "--quiet", remote)
	git("--git-dir="+remote, "config", "core.longpaths", "true")
	git("remote", "add", "origin", remote)
	hn(true, "sync", "origin")
	if !strings.Contains(git("ls-remote", "--refs", "origin"), "refs/hn/actors/"+actor) {
		t.Fatal("native actor publication missing")
	}
	// Plan, inspect, apply and resume an inert foreign archive through the real CLI.
	snapshot := migration.Snapshot{Schema: "hn.project-snapshot/1", Source: migration.Locator{Kind: "fixture", Endpoint: "https://fixture.invalid", Repository: "p1"}, SourceID: "immutable-windows-fixture", Records: []migration.Record{{Key: migration.Key{Provider: "fixture", Instance: "https://fixture.invalid", ProjectID: "p1", Kind: "issue", ID: "42"}, Revision: "r1", Author: "Foreign author", Schema: "hn.migration.issue/1", Content: json.RawMessage(`{"schema":"hn.migration.issue/1","title":"Preserved Windows issue","body":"Inert source","state":"open","type":"","labels":[],"assignees":[]}`), Links: []migration.Link{}, Blobs: []string{}}}, Blobs: []migration.Blob{}, NativeRefs: []migration.NativeRef{}, Findings: []migration.Finding{}}
	archive := filepath.Join(t.TempDir(), "source.hn")
	file, e := os.Create(archive)
	if e != nil {
		t.Fatal(e)
	}
	if e = migration.WriteArchive(context.Background(), file, snapshot, windowsNoBlobs{}, migration.DefaultLimits()); e != nil {
		file.Close()
		t.Fatal(e)
	}
	if e = file.Close(); e != nil {
		t.Fatal(e)
	}
	destination := filepath.Join(t.TempDir(), "import destination")
	git("init", "--quiet", "--initial-branch=main", destination)
	git("-C", destination, "-c", "user.name=Fixture", "-c", "user.email=fixture@hn.invalid", "commit", "--allow-empty", "-qm", "Destination")
	session := filepath.Join(t.TempDir(), "session")
	plan := []string{"migrate", "plan", "--source-kind", "archive", "--source-repository", archive, "--destination-kind", "local", "--destination-repository", destination, "--session", session}
	preview := string(hn(false, plan...))
	marker := "Preview (read only; decisions apply to these findings):\n"
	start := strings.Index(preview, marker)
	if start < 0 {
		t.Fatal("migration preview missing", preview)
	}
	var findings struct{ Findings []migration.Finding }
	if e = json.NewDecoder(strings.NewReader(preview[start+len(marker):])).Decode(&findings); e != nil {
		t.Fatal(e)
	}
	for _, finding := range findings.Findings {
		if finding.Status != "mapped" && finding.Status != "preserved" {
			plan = append(plan, "--decision", finding.ID+"=preserve")
		}
	}
	hn(true, plan...)
	hn(true, "migrate", "inspect", "--session", session)
	hn(true, "migrate", "apply", "--session", session, "--confirm-apply")
	hn(true, "migrate", "resume", "--session", session, "--confirm-apply")
	if output := hn(true, "migrate", "imports", "--repository", destination); !bytes.Contains(output, []byte("sha256:")) {
		t.Fatal("import not retained", string(output))
	}

	after, e := os.ReadFile(binary)
	if e != nil || sha256.Sum256(after) != digest {
		t.Fatal("executable changed")
	}
}

type windowsNoBlobs struct{}

func (windowsNoBlobs) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, os.ErrNotExist
}
