package main

import (
	"encoding/base64"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func actorRef(actor string) string {
	return "refs/hn/actors/" + actor
}

func proposalRef(id string) string {
	return "refs/hn/proposals/" + strings.TrimPrefix(id, "sha256:")
}

func createProposalRef(id, head string) error {
	if _, err := gitOutput("update-ref", "-m", "hn: publish proposal code", proposalRef(id), head, ""); err != nil {
		return fmt.Errorf("create proposal ref: %w", err)
	}
	return nil
}

func proposalHead(id string) (string, bool, error) {
	suffix := strings.TrimPrefix(id, "sha256:")
	out, err := gitText(
		"for-each-ref",
		"--format=%(refname) %(objectname)",
		"refs/hn/proposals",
		"refs/hn/remotes",
	)
	if err != nil {
		return "", false, err
	}
	var found string
	fields := strings.Fields(out)
	for index := 0; index+1 < len(fields); index += 2 {
		ref, object := fields[index], fields[index+1]
		matched := ref == "refs/hn/proposals/"+suffix
		if !matched {
			_, acceptedID, ok := parseAcceptedProposalRef(ref)
			matched = ok && acceptedID == id
		}
		if !matched {
			continue
		}
		if found != "" && found != object {
			return "", false, fmt.Errorf("proposal %s has conflicting code refs", shortID(id))
		}
		found = object
	}
	return found, found != "", nil
}

func appendEvent(event Event, identity *Identity) (*StoredEvent, error) {
	return appendEventWithAttachments(event, identity, nil)
}

func appendEventWithAttachments(event Event, identity *Identity, attachments map[string][]byte) (*StoredEvent, error) {
	ref := actorRef(identity.Actor)
	previousCommit, hasPrevious, err := refValue(ref)
	if err != nil {
		return nil, err
	}

	if err := ensureActorSigningRoot(identity.Actor, previousCommit); err != nil {
		return nil, err
	}

	// Refuse withdrawals before creating a signature or writing any Git object.
	if event.Kind == "run.withdraw" {
		if err := validateEventContent(event); err != nil {
			return nil, err
		}
		if len(attachments) != 0 {
			return nil, fmt.Errorf("run withdrawal does not support attachments")
		}
		if err := guardShallowEventClosure("run withdraw"); err != nil {
			return nil, err
		}
		events, err := collectEvents()
		if err != nil {
			return nil, err
		}
		byID := make(map[string]StoredEvent, len(events))
		for _, stored := range events {
			byID[stored.ID] = stored
		}
		if err := validateRunWithdrawalRelationship(StoredEvent{Event: event}, byID); err != nil {
			return nil, err
		}
		if hasPrevious {
			previous, err := readStoredEvent(previousCommit)
			if err != nil {
				return nil, err
			}
			if event.Previous != previous.ID || event.Sequence != previous.Event.Sequence+1 {
				return nil, fmt.Errorf("actor history changed while creating event; retry the command")
			}
		} else if event.Previous != "" || event.Sequence != 1 {
			return nil, fmt.Errorf("first actor event must have sequence 1 and no predecessor")
		}
	}
	payload, signature, err := encodeAndSign(event, identity)
	if err != nil {
		return nil, err
	}
	id := eventID(payload)
	if isAuditKind(event.Kind) {
		if err := validateAuditAttachments(event, attachments); err != nil {
			return nil, err
		}
		if err := importAuditPack("", attachments["audit.pack"], event); err != nil {
			return nil, err
		}
		events, err := collectEvents()
		if err != nil {
			return nil, err
		}
		byID := make(map[string]StoredEvent, len(events))
		for _, stored := range events {
			byID[stored.ID] = stored
		}
		if err := validateAuditRelationshipAt("", "", StoredEvent{ID: id, Event: event}, byID); err != nil {
			return nil, err
		}
		if err := validateCurrentAuditWrite(event, events); err != nil {
			return nil, err
		}
	} else if event.Kind == "run.result" {
		log, exists := attachments["log.txt"]
		if !exists || len(attachments) != 1 || eventID(log) != event.Log {
			return nil, fmt.Errorf("run result requires exactly one matching log attachment")
		}
	} else if len(attachments) != 0 {
		return nil, fmt.Errorf("event kind %s does not support attachments", event.Kind)
	}
	if hasPrevious {
		previous, err := readStoredEvent(previousCommit)
		if err != nil {
			return nil, fmt.Errorf("read actor head: %w", err)
		}
		if event.Previous != previous.ID || event.Sequence != previous.Event.Sequence+1 {
			return nil, fmt.Errorf("actor history changed while creating event; retry the command")
		}
	} else if event.Previous != "" || event.Sequence != 1 {
		return nil, fmt.Errorf("first actor event must have sequence 1 and no predecessor")
	}

	eventBlob, err := gitInput(payload, nil, "hash-object", "-w", "--stdin")
	if err != nil {
		return nil, err
	}
	signatureText := []byte(base64.RawStdEncoding.EncodeToString(signature))
	signatureBlob, err := gitInput(signatureText, nil, "hash-object", "-w", "--stdin")
	if err != nil {
		return nil, err
	}
	treeInput := fmt.Sprintf(
		"100644 blob %s\tevent.json\n100644 blob %s\tsignature\n",
		strings.TrimSpace(string(eventBlob)),
		strings.TrimSpace(string(signatureBlob)),
	)
	attachmentNames := make([]string, 0, len(attachments))
	for name := range attachments {
		if name == "" || name == "event.json" || name == "signature" || strings.ContainsAny(name, "/\\\x00\n\r\t") {
			return nil, fmt.Errorf("invalid attachment name %q", name)
		}
		attachmentNames = append(attachmentNames, name)
	}
	sort.Strings(attachmentNames)
	for _, name := range attachmentNames {
		blob, err := gitInput(attachments[name], nil, "hash-object", "-w", "--stdin")
		if err != nil {
			return nil, err
		}
		treeInput += fmt.Sprintf("100644 blob %s\t%s\n", strings.TrimSpace(string(blob)), name)
	}
	tree, err := gitInput([]byte(treeInput), nil, "mktree")
	if err != nil {
		return nil, err
	}

	commitArgs := []string{"commit-tree", strings.TrimSpace(string(tree)), "-m", "hn event " + id}
	if hasPrevious {
		commitArgs = append(commitArgs, "-p", previousCommit)
	}
	email := shortID(identity.Actor) + "@hn.invalid"
	env := []string{
		"GIT_AUTHOR_NAME=" + identity.Name,
		"GIT_AUTHOR_EMAIL=" + email,
		"GIT_COMMITTER_NAME=" + identity.Name,
		"GIT_COMMITTER_EMAIL=" + email,
	}
	commit, err := gitInput(nil, env, commitArgs...)
	if err != nil {
		return nil, err
	}
	commitID := strings.TrimSpace(string(commit))

	if event.Publication != nil {
		old := previousCommit
		if !hasPrevious {
			old = strings.Repeat("0", len(commitID))
		}
		transaction := fmt.Sprintf("start\nverify %s %s\nupdate %s %s %s\ncreate %s %s\nprepare\ncommit\n",
			event.Publication.BaseRef, event.Base, ref, commitID, old, proposalRef(id), event.Head)
		if _, err := gitInput([]byte(transaction), nil, "update-ref", "--no-deref", "--stdin", "-m", "hn: publish proposal"); err != nil {
			return nil, fmt.Errorf("publish proposal: %w", err)
		}
		return &StoredEvent{ID: id, Commit: commitID, Event: event, Payload: payload, Signature: signature, Attachments: attachments}, nil
	}

	updateArgs := []string{"update-ref", "-m", "hn: append " + event.Kind, ref, commitID}
	if hasPrevious {
		updateArgs = append(updateArgs, previousCommit)
	} else {
		// An empty old value means the ref must not already exist, and works in
		// repositories using either SHA-1 or SHA-256 object IDs.
		updateArgs = append(updateArgs, "")
	}
	if _, err := gitOutput(updateArgs...); err != nil {
		return nil, fmt.Errorf("append event: %w", err)
	}

	return &StoredEvent{ID: id, Commit: commitID, Event: event, Payload: payload, Signature: signature, Attachments: attachments}, nil
}

// ensureActorSigningRoot compares only this signer's accepted histories. A
// remote head is evidence to reconcile explicitly, never a signing ref to adopt.
// An older signed prefix is harmless even if Git transported it differently.
func ensureActorSigningRoot(actor, head string) error {
	refs, err := gitText("for-each-ref", "--format=%(refname) %(objectname)", "refs/hn/remotes")
	if err != nil {
		return err
	}
	var accepted []string
	fields := strings.Fields(refs)
	for i := 0; i+1 < len(fields); i += 2 {
		_, owner, ok := parseAcceptedActorRef(fields[i])
		if ok && owner == actor {
			accepted = append(accepted, fields[i+1])
		}
	}
	if len(accepted) == 0 {
		return nil
	}
	gitDir, err := requireGitRepository()
	if err != nil {
		return err
	}
	admission, err := newReplicationAcceptanceReader(gitDir)
	if err != nil {
		return err
	}
	cache := make(map[string]StoredEvent)
	readChain := func(root string) ([]string, error) {
		if root == "" {
			return nil, nil
		}
		text, err := gitText("rev-list", "--reverse", root)
		if err != nil {
			return nil, err
		}
		var events []StoredEvent
		for _, commit := range strings.Fields(text) {
			if err := admission.check(commit); err != nil {
				return nil, err
			}
			stored, ok := cache[commit]
			if !ok {
				verified, err := readStoredEventAt("", commit)
				if err != nil {
					return nil, err
				}
				stored = *verified
				cache[commit] = stored
			}
			if stored.Event.Actor != actor {
				return nil, fmt.Errorf("actor signing root contains another identity")
			}
			events = append(events, stored)
		}
		if err := validateActorChains(events); err != nil {
			return nil, err
		}
		sort.Slice(events, func(i, j int) bool { return events[i].Event.Sequence < events[j].Event.Sequence })
		ids := make([]string, len(events))
		for i, event := range events {
			ids[i] = event.ID
		}
		return ids, nil
	}
	local, err := readChain(head)
	if err != nil {
		return fmt.Errorf("verify actor signing root: %w", err)
	}
	for _, root := range accepted {
		chain, err := readChain(root)
		if err != nil {
			return fmt.Errorf("verify accepted actor history: %w", err)
		}
		if err := requireSigningPrefix(local, chain, "actor"); err != nil {
			return err
		}
	}
	return nil
}

// Both protocols compare verified signed IDs at every sequence, not timestamps,
// Git ancestry alone, or only a maximum sequence (which misses equal-size forks).
func requireSigningPrefix(local, accepted []string, kind string) error {
	if len(accepted) <= len(local) {
		for i, id := range accepted {
			if local[i] != id {
				return fmt.Errorf("%s signing root diverges from known accepted history; fence prior writers and explicitly reconcile verified roots", kind)
			}
		}
		return nil
	}
	return fmt.Errorf("%s signing root is missing or stale against known accepted history; fence prior writers and explicitly restore the verified root", kind)
}

func nextEvent(identity *Identity, kind string) (Event, error) {
	ref := actorRef(identity.Actor)
	head, exists, err := refValue(ref)
	if err != nil {
		return Event{}, err
	}
	if !exists {
		return newEvent(identity, kind, 1, ""), nil
	}
	previous, err := readStoredEvent(head)
	if err != nil {
		return Event{}, fmt.Errorf("read previous actor event: %w", err)
	}
	if previous.Event.Actor != identity.Actor {
		return Event{}, fmt.Errorf("actor ref contains an event from another identity")
	}
	return newEvent(identity, kind, previous.Event.Sequence+1, previous.ID), nil
}

func loadStoredEvent(commit string) (*StoredEvent, error) {
	gitDir, err := requireGitRepository()
	if err != nil {
		return nil, err
	}
	if err := replicationPendingError(gitDir, commit); err != nil {
		return nil, err
	}
	return loadStoredEventAt("", commit)
}

// readStoredEvent verifies the signed record without importing audit packs.
// Position discovery and writer preflight must remain free of object writes.
func readStoredEvent(commit string) (*StoredEvent, error) {
	gitDir, err := requireGitRepository()
	if err != nil {
		return nil, err
	}
	if err := replicationPendingError(gitDir, commit); err != nil {
		return nil, err
	}
	return readStoredEventAt("", commit)
}

func loadStoredEventAt(gitDir, commit string) (*StoredEvent, error) {
	stored, err := readStoredEventAt(gitDir, commit)
	if err != nil {
		return nil, err
	}
	if isAuditKind(stored.Event.Kind) {
		if err := loadStoredAttachmentsAt(gitDir, commit, stored); err != nil {
			return nil, err
		}
		if err := importAuditPack(gitDir, stored.Attachments["audit.pack"], stored.Event); err != nil {
			return nil, err
		}
	}
	// Run results carry no attachment bytes yet: load them only when the
	// caller keeps them, and drop them right after verification when a list
	// or status read is collecting the whole history.
	if stored.Event.Kind == "run.result" && !releaseCollectedAttachments {
		if err := loadStoredAttachmentsAt(gitDir, commit, stored); err != nil {
			return nil, err
		}
	}
	// Every attachment was verified above; the list, status and run reads need
	// the verdict, not the megabytes of every log and audit pack.
	if releaseCollectedAttachments {
		slim := stored.withReleasedAttachments(gitDir)
		stored = &slim
	}
	return stored, nil
}

func readStoredEventAt(gitDir, commit string) (*StoredEvent, error) {
	batch, err := newEventBatch(gitDir)
	if err != nil {
		return nil, err
	}
	defer batch.Close()
	return readStoredEventFromBatch(batch, gitDir, commit)
}

// loadStoredAttachmentsAt loads the verified attachment bytes a caller actually
// needs (display commands and audit pack import). It is deliberately explicit so
// every other read path stays O(payload) in memory.
func loadStoredAttachmentsAt(gitDir, commit string, stored *StoredEvent) error {
	if stored.Attachments != nil || stored.released != nil {
		return nil
	}
	event := stored.Event
	attachments := make(map[string][]byte)
	names := []string{}
	switch {
	case isAuditKind(event.Kind):
		names = append(names, "audit.pack")
		if event.Kind == "audit.result" {
			names = append(names, "log.txt")
		}
	case event.Kind == "run.result":
		names = append(names, "log.txt")
	default:
		return nil
	}
	for _, name := range names {
		limit := int64(maxAuditPack)
		if name == "log.txt" {
			limit = maxRunLogSize
		}
		size, err := gitTextAt(gitDir, "cat-file", "-s", commit+":"+name)
		if err != nil {
			return err
		}
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil || n < 0 || n > limit {
			return fmt.Errorf("audit attachment %s exceeds bounds", name)
		}
		raw, err := gitOutputAt(gitDir, "show", commit+":"+name)
		if err != nil {
			return err
		}
		attachments[name] = raw
	}
	if isAuditKind(event.Kind) {
		if err := validateAuditAttachments(event, attachments); err != nil {
			return err
		}
	} else if eventID(attachments["log.txt"]) != event.Log {
		return fmt.Errorf("run result %s log digest does not match", shortID(stored.ID))
	}
	stored.Attachments = attachments
	return nil
}

// auditAttachmentLimit is the largest size an audit fact accepts for the named
// attachment.
func auditAttachmentLimit(name string) int64 {
	if name == "log.txt" {
		return maxRunLogSize
	}
	return maxAuditPack
}

// readAttachmentAt reads one blob of an event commit. A limit of zero or more
// is checked against the blob's size before any of it is read.
func readAttachmentAt(gitDir, commit, name string, limit int64) ([]byte, error) {
	if limit >= 0 {
		size, err := gitTextAt(gitDir, "cat-file", "-s", commit+":"+name)
		if err != nil {
			return nil, err
		}
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil || n < 0 || n > limit {
			return nil, fmt.Errorf("audit attachment %s exceeds bounds", name)
		}
	}
	return gitOutputAt(gitDir, "show", commit+":"+name)
}

func loadActorEventsAt(gitDir, head string) ([]StoredEvent, error) {
	chain, err := gitTextAt(gitDir, "rev-list", "--reverse", head)
	if err != nil {
		return nil, err
	}
	commits := strings.Fields(chain)
	events := make([]StoredEvent, 0, len(commits))
	batch, err := newEventBatch(gitDir)
	if err != nil {
		return nil, err
	}
	defer batch.Close()
	for _, commit := range commits {
		if gitDir == "" {
			repositoryDir, err := requireGitRepository()
			if err != nil {
				return nil, err
			}
			if err := replicationPendingError(repositoryDir, commit); err != nil {
				return nil, err
			}
		}
		stored, err := readStoredEventFromBatch(batch, gitDir, commit)
		if err != nil {
			return nil, err
		}
		if isAuditKind(stored.Event.Kind) {
			if err := loadStoredAttachmentsAt(gitDir, commit, stored); err != nil {
				return nil, err
			}
			if err := importAuditPack(gitDir, stored.Attachments["audit.pack"], stored.Event); err != nil {
				return nil, err
			}
		}
		// Quarantine chains are an import boundary: the fetched attachment bytes
		// must match the signed digest before promotion. Local chains keep the
		// metadata-only read; git's object hashing already covers corruption and
		// display/import paths verify the digest against the signed claim.
		if gitDir != "" {
			if err := verifyAttachmentDigest(batch, commit, stored); err != nil {
				return nil, err
			}
		}
		if releaseCollectedAttachments {
			if stored.Event.Kind == "run.result" {
				// Record the verified log size so Attachment can re-read it on
				// demand, then drop the bytes.
				if err := loadStoredAttachmentsAt(gitDir, commit, stored); err != nil {
					return nil, err
				}
			}
			slim := stored.withReleasedAttachments(gitDir)
			stored = &slim
		}
		events = append(events, *stored)
	}
	return events, nil
}

func collectEvents() ([]StoredEvent, error) {
	refOutput, err := gitText("for-each-ref", "--format=%(refname) %(objectname)", "refs/hn/actors", "refs/hn/remotes")
	if err != nil {
		return nil, err
	}
	if refOutput == "" {
		return nil, nil
	}

	commits := make(map[string]struct{})
	fields := strings.Fields(refOutput)
	for index := 0; index+1 < len(fields); index += 2 {
		ref, head := fields[index], fields[index+1]
		if strings.HasPrefix(ref, "refs/hn/actors/") {
			actor := strings.TrimPrefix(ref, "refs/hn/actors/")
			if !validActorFingerprint(actor) {
				return nil, fmt.Errorf("invalid local actor ref %s", ref)
			}
		} else if _, _, ok := parseAcceptedActorRef(ref); !ok {
			continue
		}
		chain, err := gitText("rev-list", "--reverse", head)
		if err != nil {
			return nil, err
		}
		for _, commit := range strings.Fields(chain) {
			commits[commit] = struct{}{}
		}
	}

	gitDir, err := requireGitRepository()
	if err != nil {
		return nil, err
	}
	acceptance, err := newReplicationAcceptanceReader(gitDir)
	if err != nil {
		return nil, err
	}
	events := make([]StoredEvent, 0, len(commits))
	batch, err := newEventBatch("")
	if err != nil {
		return nil, err
	}
	defer batch.Close()
	for commit := range commits {
		if err := acceptance.check(commit); err != nil {
			return nil, err
		}
		stored, err := readStoredEventFromBatch(batch, "", commit)
		if err != nil {
			return nil, err
		}
		if isAuditKind(stored.Event.Kind) {
			if err := loadStoredAttachmentsAt("", commit, stored); err != nil {
				return nil, err
			}
			if err := importAuditPack("", stored.Attachments["audit.pack"], stored.Event); err != nil {
				return nil, err
			}
		}
		if releaseCollectedAttachments {
			if stored.Event.Kind == "run.result" {
				// Record the verified log size so Attachment can re-read it on
				// demand, then drop the bytes.
				if err := loadStoredAttachmentsAt("", commit, stored); err != nil {
					return nil, err
				}
			}
			slim := stored.withReleasedAttachments("")
			stored = &slim
		}
		events = append(events, *stored)
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].Event.Timestamp != events[j].Event.Timestamp {
			return events[i].Event.Timestamp < events[j].Event.Timestamp
		}
		return events[i].ID < events[j].ID
	})
	if err := validateActorChains(events); err != nil {
		return nil, err
	}
	if err := validateEventRelationships(events); err != nil {
		return nil, err
	}
	return events, nil
}

func validateEventRelationships(events []StoredEvent) error {
	if _, err := validateResourceRelationships(events); err != nil {
		return err
	}
	if _, err := validateIssueRelationships(events); err != nil {
		return err
	}
	byID := make(map[string]StoredEvent, len(events))
	for _, stored := range events {
		byID[stored.ID] = stored
	}
	for _, stored := range events {
		event := stored.Event
		if isAuditKind(event.Kind) {
			if err := validateAuditRelationshipAt("", "", stored, byID); err != nil {
				return err
			}
		}
		switch event.Kind {
		case "issue.comment":
			subject, exists := byID[event.Subject]
			if !exists || subject.Event.Kind != "issue.open" {
				return fmt.Errorf("comment %s does not reference an available issue", shortID(stored.ID))
			}
		case "proposal.revise":
			predecessor, exists := byID[event.Subject]
			if !exists || !isProposalKind(predecessor.Event.Kind) {
				return fmt.Errorf("revision %s does not reference an available proposal", shortID(stored.ID))
			}
			if predecessor.Event.Actor != event.Actor {
				return fmt.Errorf("revision %s is not signed by predecessor author %s", shortID(stored.ID), shortID(predecessor.Event.Actor))
			}
		case "proposal.inline":
			if subject, ok := byID[event.Subject]; !ok || !isProposalKind(subject.Event.Kind) {
				return fmt.Errorf("inline comment proposal unavailable")
			}
			if event.Inline.ReplyTo != "" && !matchingInlineThread(event, byID[event.Inline.ReplyTo].Event) {
				return fmt.Errorf("inline comment thread unavailable")
			}
		case "review.submit":
			subject, exists := byID[event.Subject]
			if !exists || !isProposalKind(subject.Event.Kind) {
				return fmt.Errorf("review %s does not reference an available proposal", shortID(stored.ID))
			}
		case "run.request":
			subject, exists := byID[event.Subject]
			if !exists || !isProposalKind(subject.Event.Kind) || subject.Event.Head != event.Commit {
				return fmt.Errorf("run request %s does not match an available proposal", shortID(stored.ID))
			}
		case "run.withdraw":
			if err := validateRunWithdrawalRelationship(stored, byID); err != nil {
				return err
			}
		case "run.result":
			request, exists := byID[event.Subject]
			if !exists || request.Event.Kind != "run.request" ||
				request.Event.Commit != event.Commit || request.Event.Pipeline != event.Pipeline || request.Event.Definition != event.Definition {
				return fmt.Errorf("run result %s does not match an available request", shortID(stored.ID))
			}
		case "proposal.decision":
			proposal, exists := byID[event.Subject]
			if !exists || !isProposalKind(proposal.Event.Kind) {
				return fmt.Errorf("decision %s does not reference an available proposal", shortID(stored.ID))
			}
			if err := validateDecisionEvent(stored, proposal, byID); err != nil {
				return err
			}
		case "proposal.merged":
			proposal, exists := byID[event.Subject]
			if !exists {
				return fmt.Errorf("merge %s does not match an available proposal", shortID(stored.ID))
			}
			if err := validateProposalMergeBinding(stored, proposal); err != nil {
				return err
			}
			if err := validateMergeEvent(stored, proposal, byID); err != nil {
				return err
			}
		case "identity.accept":
			authorization, exists := byID[event.Subject]
			if !exists {
				continue
			}
			if authorization.Event.Kind != "identity.authorize" {
				return fmt.Errorf("identity acceptance %s does not reference an authorization", shortID(stored.ID))
			}
			if event.Actor != authorization.Event.TargetActor || event.PublicKey != authorization.Event.TargetKey {
				return fmt.Errorf("identity acceptance %s is not signed by the authorization target", shortID(stored.ID))
			}
		}
	}
	return validateRevisionGraph(events, byID)
}

func validateProposalMergeBinding(merge, proposal StoredEvent) error {
	if !isProposalKind(proposal.Event.Kind) || merge.Event.Subject != proposal.ID || merge.Event.Head != proposal.Event.Head {
		return fmt.Errorf("merge %s does not match proposal %s immutable head %s", merge.ID, proposal.ID, proposal.Event.Head)
	}
	return nil
}

func validateRevisionGraph(events []StoredEvent, byID map[string]StoredEvent) error {
	const (
		visiting = 1
		visited  = 2
	)
	state := make(map[string]uint8)
	var visit func(string) error
	visit = func(id string) error {
		switch state[id] {
		case visiting:
			return fmt.Errorf("revision lineage contains a cycle at %s", shortID(id))
		case visited:
			return nil
		}
		stored, exists := byID[id]
		if !exists || stored.Event.Kind != "proposal.revise" {
			return nil
		}
		state[id] = visiting
		if err := visit(stored.Event.Subject); err != nil {
			return err
		}
		state[id] = visited
		return nil
	}
	for _, stored := range events {
		if stored.Event.Kind == "proposal.revise" {
			if err := visit(stored.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

type eventResolutionError struct {
	query     string
	ambiguous bool
}

func (e *eventResolutionError) Error() string {
	if e.ambiguous {
		return fmt.Sprintf("event prefix %q is ambiguous", e.query)
	}
	return fmt.Sprintf("event %q not found", e.query)
}
func (e *eventResolutionError) NativeCode() string {
	if e.ambiguous {
		return "ambiguous_id"
	}
	return "not_found"
}

func resolveEvent(events []StoredEvent, query string) (*StoredEvent, error) {
	query = strings.TrimPrefix(query, "sha256:")
	var match *StoredEvent
	for i := range events {
		candidate := strings.TrimPrefix(events[i].ID, "sha256:")
		if strings.HasPrefix(candidate, query) {
			if match != nil && match.ID != events[i].ID {
				return nil, &eventResolutionError{query: query, ambiguous: true}
			}
			match = &events[i]
		}
	}
	if match == nil {
		return nil, &eventResolutionError{query: query}
	}
	return match, nil
}

func requireFullEventID(query string) error {
	if !validEventID(query) {
		return fmt.Errorf("event ID must be full and valid (sha256:<64-hex>)")
	}
	return nil
}

func validateActorChains(events []StoredEvent) error {
	byActor := make(map[string][]int)
	for index := range events {
		actor := events[index].Event.Actor
		byActor[actor] = append(byActor[actor], index)
	}
	for actor, chain := range byActor {
		sort.Slice(chain, func(i, j int) bool { return events[chain[i]].Event.Sequence < events[chain[j]].Event.Sequence })
		for index, eventIndex := range chain {
			stored := &events[eventIndex]
			var previous *StoredEvent
			if index > 0 {
				previous = &events[chain[index-1]]
			}
			if previous != nil && previous.Event.Sequence == stored.Event.Sequence && previous.ID != stored.ID {
				return fmt.Errorf("actor %s has conflicting sequence %s", shortID(actor), strconv.FormatUint(stored.Event.Sequence, 10))
			}
			wantSequence := uint64(index + 1)
			if stored.Event.Sequence != wantSequence {
				return fmt.Errorf("actor %s has invalid sequence %s", shortID(actor), strconv.FormatUint(stored.Event.Sequence, 10))
			}
			wantPrevious := ""
			if previous != nil {
				wantPrevious = previous.ID
			}
			if stored.Event.Previous != wantPrevious {
				return fmt.Errorf("actor %s has a broken event chain at sequence %s", shortID(actor), strconv.FormatUint(stored.Event.Sequence, 10))
			}
		}
	}
	return nil
}
