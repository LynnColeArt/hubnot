package main

// Batched event reads.
//
// History loading used to fork `git show`/`git cat-file` several times per
// signed event: proposal list/status, audit listing and replication on a busy
// repository spent minutes in process spawns. One long-lived
// `git cat-file --batch` now serves every object request for a whole walk.
//
// Attachments (run result logs, audit packs) are validated from transient bytes
// or streamed through a hasher and never retained; see
// loadStoredAttachmentsAt for the explicit content-loading path.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func decodeSignature(encoded string) ([]byte, error) {
	return base64.RawStdEncoding.DecodeString(encoded)
}

type eventBatch struct {
	gitDir   string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   *bufio.Reader
	stderr   bytes.Buffer
	oidLen   int
	scratch  []byte
	checkCmd *exec.Cmd
	checkIn  io.WriteCloser
	checkOut *bufio.Reader
	checkErr bytes.Buffer
}

func newEventBatch(gitDir string) (*eventBatch, error) {
	format, err := gitTextAt(gitDir, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	oidLen := 20
	if format == "sha256" {
		oidLen = 32
	}
	args := []string{}
	if gitDir != "" {
		args = append(args, "--git-dir="+gitDir)
	}
	args = append(args, "cat-file", "--batch")
	cmd := exec.Command("git", args...)
	cmd.Env = os.Environ()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	batch := &eventBatch{gitDir: gitDir, cmd: cmd, stdin: stdin, oidLen: oidLen}
	cmd.Stderr = &batch.stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	batch.stdout = bufio.NewReaderSize(stdout, 256*1024)
	checkArgs := []string{}
	if gitDir != "" {
		checkArgs = append(checkArgs, "--git-dir="+gitDir)
	}
	checkArgs = append(checkArgs, "cat-file", "--batch-check")
	check := exec.Command("git", checkArgs...)
	check.Env = os.Environ()
	batch.checkIn, err = check.StdinPipe()
	if err != nil {
		batch.Close()
		return nil, err
	}
	checkOut, err := check.StdoutPipe()
	if err != nil {
		batch.Close()
		return nil, err
	}
	check.Stderr = &batch.checkErr
	if err := check.Start(); err != nil {
		batch.Close()
		return nil, err
	}
	batch.checkCmd = check
	batch.checkOut = bufio.NewReader(checkOut)
	return batch, nil
}

// size is a metadata-only probe used by budget measurement.
func (b *eventBatch) size(spec string) (int64, error) {
	if _, err := io.WriteString(b.checkIn, spec+"\n"); err != nil {
		return 0, err
	}
	line, err := b.checkOut.ReadString('\n')
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(strings.TrimSuffix(line, "\n"))
	if len(fields) != 3 || fields[1] == "missing" {
		return 0, fmt.Errorf("unreadable attachment %s", spec)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return 0, fmt.Errorf("invalid attachment size for %s", spec)
	}
	return size, nil
}

// newEventBatchCheck is the metadata-only companion used for budget probes.
func newEventBatchCheck(gitDir string) (*eventBatch, error) {
	args := []string{}
	if gitDir != "" {
		args = append(args, "--git-dir="+gitDir)
	}
	args = append(args, "cat-file", "--batch-check")
	cmd := exec.Command("git", args...)
	cmd.Env = os.Environ()
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	batch := &eventBatch{gitDir: gitDir, cmd: cmd, stdin: in, oidLen: 32}
	cmd.Stderr = &batch.checkErr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	batch.checkIn = in
	batch.checkOut = bufio.NewReader(out)
	batch.checkCmd = cmd
	return batch, nil
}

// check reports object metadata without transferring the body. History reads use
// it to prove attachment presence and bounds; content digests are verified only
// when a command actually loads the bytes (loadStoredAttachmentsAt) or when a
// replication import writes them.
func (b *eventBatch) check(spec string, limit int64) (string, int64, error) {
	if _, err := io.WriteString(b.checkIn, spec+"\n"); err != nil {
		return "", 0, err
	}
	line, err := b.checkOut.ReadString('\n')
	if err != nil {
		return "", 0, err
	}
	line = strings.TrimSuffix(line, "\n")
	if strings.HasSuffix(line, " missing") {
		return "", 0, fmt.Errorf("git object missing: %s", spec)
	}
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return "", 0, fmt.Errorf("unexpected git cat-file header for %s", spec)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 || size > limit {
		return "", 0, fmt.Errorf("git object %s exceeds the size limit", spec)
	}
	return fields[1], size, nil
}

func (b *eventBatch) Close() error {
	if b.checkIn != nil {
		_ = b.checkIn.Close()
	}
	if b.checkCmd != nil {
		_ = b.checkCmd.Wait()
	}
	if b.stdin != nil {
		_ = b.stdin.Close()
	}
	err := b.cmd.Wait()
	if err != nil {
		message := strings.TrimSpace(b.stderr.String())
		if message != "" {
			return fmt.Errorf("git cat-file --batch: %s", message)
		}
		return err
	}
	return nil
}

func (b *eventBatch) header(spec string) (string, int64, error) {
	if _, err := io.WriteString(b.stdin, spec+"\n"); err != nil {
		return "", 0, err
	}
	line, err := b.stdout.ReadString('\n')
	if err != nil {
		return "", 0, err
	}
	line = strings.TrimSuffix(line, "\n")
	if strings.HasSuffix(line, " missing") {
		return "", 0, fmt.Errorf("git object missing: %s", spec)
	}
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return "", 0, fmt.Errorf("unexpected git cat-file header for %s", spec)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 {
		return "", 0, fmt.Errorf("invalid git object size for %s", spec)
	}
	return fields[1], size, nil
}

// read returns the object body. It is only used for small objects and for
// attachments whose whole body must be parsed (audit packs).
func (b *eventBatch) read(spec string, limit int64) ([]byte, string, error) {
	kind, size, err := b.header(spec)
	if err != nil {
		return nil, "", err
	}
	if size > limit {
		return nil, "", fmt.Errorf("git object %s exceeds the size limit", spec)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(b.stdout, body); err != nil {
		return nil, "", err
	}
	if _, err := b.stdout.ReadByte(); err != nil {
		return nil, "", err
	}
	return body, kind, nil
}

// hash streams the object through SHA-256 without retaining it and returns the
// `sha256:<hex>` event ID of its contents.
func (b *eventBatch) hash(spec string, limit int64) (string, int64, error) {
	kind, size, err := b.header(spec)
	if err != nil {
		return "", 0, err
	}
	if size > limit {
		return "", 0, fmt.Errorf("git object %s exceeds the size limit", spec)
	}
	hasher := sha256.New()
	remaining := size
	if cap(b.scratch) < 64*1024 {
		b.scratch = make([]byte, 64*1024)
	}
	chunk := b.scratch[:64*1024]
	for remaining > 0 {
		want := int64(len(chunk))
		if remaining < want {
			want = remaining
		}
		if _, err := io.ReadFull(b.stdout, chunk[:want]); err != nil {
			return "", 0, err
		}
		hasher.Write(chunk[:want])
		remaining -= want
	}
	if _, err := b.stdout.ReadByte(); err != nil {
		return "", 0, err
	}
	_ = kind
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), size, nil
}

type batchTreeEntry struct {
	mode string
	name string
}

// tree reads and parses the tree object of a commit so the same structural
// validation as the single-event reader applies without spawning ls-tree.
func (b *eventBatch) tree(commit string) ([]batchTreeEntry, error) {
	body, kind, err := b.read(commit+"^{tree}", 32*1024*1024)
	if err != nil {
		return nil, err
	}
	if kind != "tree" {
		return nil, fmt.Errorf("commit %s tree is not a tree object", commit)
	}
	entries := []batchTreeEntry{}
	for offset := 0; offset < len(body); {
		space := bytes.IndexByte(body[offset:], ' ')
		if space < 0 {
			return nil, fmt.Errorf("malformed tree entry")
		}
		mode := string(body[offset : offset+space])
		offset += space + 1
		nul := bytes.IndexByte(body[offset:], 0)
		if nul < 0 {
			return nil, fmt.Errorf("malformed tree entry name")
		}
		name := string(body[offset : offset+nul])
		offset += nul + 1
		if offset+b.oidLen > len(body) {
			return nil, fmt.Errorf("truncated tree entry object id")
		}
		offset += b.oidLen
		entries = append(entries, batchTreeEntry{mode: mode, name: name})
	}
	return entries, nil
}

// validatedEventTree applies the event tree contract to parsed entries.
func validatedEventTree(event StoredEvent, entries []batchTreeEntry) error {
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.mode != "100644" || strings.Contains(entry.name, "/") || names[entry.name] {
			return fmt.Errorf("event %s has unsupported tree entry %q", event.ID, entry.name)
		}
		names[entry.name] = true
	}
	return validateEventTreeNames(event, names)
}

// verifyAttachmentDigest streams an event's log attachment through SHA-256 and
// checks it against the signed digest, without retaining the bytes.
func verifyAttachmentDigest(batch *eventBatch, commit string, stored *StoredEvent) error {
	expected := ""
	switch {
	case stored.Event.Kind == "run.result":
		expected = stored.Event.Log
	case stored.Event.Kind == "audit.result":
		expected = stored.Event.Audit.Log
	default:
		return nil
	}
	actual, _, err := batch.hash(commit+":log.txt", maxRunLogSize)
	if err != nil {
		return fmt.Errorf("verify %s %s: %w", stored.Event.Kind, shortID(stored.ID), err)
	}
	if actual != expected {
		return fmt.Errorf("run result %s log digest does not match", shortID(stored.ID))
	}
	return nil
}

func readStoredEventFromBatch(batch *eventBatch, gitDir, commit string) (*StoredEvent, error) {
	payload, _, err := batch.read(commit+":event.json", 16*1024*1024)
	if err != nil {
		return nil, err
	}
	signatureEncoded, _, err := batch.read(commit+":signature", 4096)
	if err != nil {
		return nil, err
	}
	signature, err := decodeSignature(strings.TrimSpace(string(signatureEncoded)))
	if err != nil {
		return nil, fmt.Errorf("invalid signature encoding in %s", commit)
	}
	event, id, err := verifyEvent(payload, signature)
	if err != nil {
		return nil, fmt.Errorf("verify %s: %w", commit, err)
	}
	stored := StoredEvent{ID: id, Commit: commit, Event: event, Payload: payload, Signature: signature}
	if event.Kind == "run.withdraw" || isAuditKind(event.Kind) {
		entries, err := batch.tree(commit)
		if err != nil {
			return nil, err
		}
		if err := validatedEventTree(stored, entries); err != nil {
			return nil, err
		}
	}
	// Attachments are proven present and bounded here (metadata only). Content
	// digests are verified when the bytes are loaded for display/import, so a
	// history walk stays O(payload) instead of O(sum of every CI log).
	if isAuditKind(event.Kind) {
		if _, _, err := batch.check(commit+":audit.pack", maxAuditPack); err != nil {
			return nil, err
		}
		if event.Kind == "audit.result" {
			if _, _, err := batch.check(commit+":log.txt", maxRunLogSize); err != nil {
				return nil, err
			}
		}
	}
	if event.Kind == "run.result" {
		if _, _, err := batch.check(commit+":log.txt", maxRunLogSize); err != nil {
			return nil, fmt.Errorf("run result %s has no log attachment", shortID(id))
		}
	}
	return &stored, nil
}
