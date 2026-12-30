package main

import (
	"math"
	"strings"
)

// decodeReplicationReceiptWithoutOutcomes decodes a receipt like
// replicationTransactionRecord does, with the same strictness, and keeps none of
// its outcomes.
//
// A receipt is mostly its outcomes, and the acceptance state never reads them,
// but a corrupt outcome must still fail the load. The general decoder checks
// them at a few tens of MB/s, scanning them three times. This reads the layout
// hn itself writes with one pass over the outcome bytes and hands only the rest
// of the receipt to the general decoder. Whatever is outside that layout
// (another key case, an escaped key, an unusual number, any syntax error) goes
// to the general decoder whole, so the scanner can accept less than the general
// decoder does but never more.
func decodeReplicationReceiptWithoutOutcomes(encoded []byte, description string) (replicationTransactionRecord, error) {
	if rest, ok := receiptWithOutcomesNulled(encoded); ok {
		var record replicationTransactionRecord
		if err := decodePrivateJSON(rest, &record, description); err != nil {
			return replicationTransactionRecord{}, err
		}
		return record, nil
	}
	return decodeReplicationReceiptStrict(encoded, description)
}

// decodeReplicationReceiptStrict is the reference decoder: encoding/json with
// unknown fields refused, outcomes checked one at a time and released.
func decodeReplicationReceiptStrict(encoded []byte, description string) (replicationTransactionRecord, error) {
	var summary replicationReceiptSummary
	if err := decodePrivateJSON(encoded, &summary, description); err != nil {
		return replicationTransactionRecord{}, err
	}
	return summary.replicationTransactionRecord, nil
}

// receiptWithOutcomesNulled checks the one top-level "outcomes" member of a
// receipt against the layout hn writes and returns the receipt with that value
// replaced by null. It reports false unless the receipt is an object whose
// "outcomes" key is spelled exactly once in plain ASCII and no other key is
// spelled like it in any case; every other key is left to the decoder of the
// rest.
func receiptWithOutcomesNulled(encoded []byte) ([]byte, bool) {
	i := skipJSONSpace(encoded, 0)
	if i >= len(encoded) || encoded[i] != '{' {
		return nil, false
	}
	i++
	valueStart, valueEnd := -1, -1
	for {
		i = skipJSONSpace(encoded, i)
		if i >= len(encoded) || encoded[i] != '"' {
			return nil, false
		}
		end := i + 1
		for end < len(encoded) && encoded[end] != '"' {
			if encoded[end] == '\\' || encoded[end] < 0x20 || encoded[end] >= 0x80 {
				return nil, false
			}
			end++
		}
		if end >= len(encoded) {
			return nil, false
		}
		key := encoded[i+1 : end]
		i = skipJSONSpace(encoded, end+1)
		if i >= len(encoded) || encoded[i] != ':' {
			return nil, false
		}
		i = skipJSONSpace(encoded, i+1)
		var next int
		if string(key) == "outcomes" {
			if valueStart >= 0 {
				return nil, false
			}
			// The one scan of the outcome bytes: it both checks them and finds
			// where they end.
			scanner := outcomeScanner{b: encoded, i: i}
			if !scanner.value() {
				return nil, false
			}
			valueStart, valueEnd, next = i, scanner.i, scanner.i
		} else if next = skipJSONValue(encoded, i); next < 0 || strings.EqualFold(string(key), "outcomes") {
			return nil, false
		}
		i = skipJSONSpace(encoded, next)
		if i >= len(encoded) {
			return nil, false
		}
		if encoded[i] == ',' {
			i++
			continue
		}
		if encoded[i] != '}' {
			return nil, false
		}
		i++
		break
	}
	if valueStart < 0 || skipJSONSpace(encoded, i) != len(encoded) {
		return nil, false
	}
	rest := make([]byte, 0, len(encoded)-(valueEnd-valueStart)+len("null"))
	rest = append(rest, encoded[:valueStart]...)
	rest = append(rest, "null"...)
	rest = append(rest, encoded[valueEnd:]...)
	return rest, true
}

// outcomeScanner checks the layout json.Marshal gives []ReplicationOutcome,
// plus the whitespace json.MarshalIndent adds. Each method returns false at the
// first byte it does not expect, without saying why.
type outcomeScanner struct {
	b []byte
	i int
}

// value reads the outcomes of a receipt: null or a list.
func (s *outcomeScanner) value() bool { return s.null() || s.list() }

func (s *outcomeScanner) space() { s.i = skipJSONSpace(s.b, s.i) }

func (s *outcomeScanner) byte(c byte) bool {
	if s.i < len(s.b) && s.b[s.i] == c {
		s.i++
		return true
	}
	return false
}

func (s *outcomeScanner) null() bool {
	if len(s.b)-s.i >= 4 && s.b[s.i] == 'n' && string(s.b[s.i:s.i+4]) == "null" {
		s.i += 4
		return true
	}
	return false
}

// sequence reads items separated by commas up to the closing byte, calling
// item for each. The opening byte has been consumed.
func (s *outcomeScanner) sequence(closing byte, item func() bool) bool {
	s.space()
	if s.byte(closing) {
		return true
	}
	for {
		if !item() {
			return false
		}
		s.space()
		if s.byte(closing) {
			return true
		}
		if !s.byte(',') {
			return false
		}
		s.space()
	}
}

func (s *outcomeScanner) list() bool {
	return s.byte('[') && s.sequence(']', func() bool { return s.null() || s.byte('{') && s.outcome() })
}

func (s *outcomeScanner) outcome() bool { return s.sequence('}', s.outcomeMember) }

// key reads an object key without escapes and returns it.
func (s *outcomeScanner) key() ([]byte, bool) {
	if !s.byte('"') {
		return nil, false
	}
	start := s.i
	for s.i < len(s.b) && s.b[s.i] != '"' {
		if s.b[s.i] == '\\' || s.b[s.i] < 0x20 || s.b[s.i] >= 0x80 {
			return nil, false
		}
		s.i++
	}
	if s.i >= len(s.b) {
		return nil, false
	}
	key := s.b[start:s.i]
	s.i++
	s.space()
	if !s.byte(':') {
		return nil, false
	}
	s.space()
	return key, true
}

func (s *outcomeScanner) outcomeMember() bool {
	key, ok := s.key()
	if !ok {
		return false
	}
	switch string(key) {
	case "kind", "id", "status", "diagnostic", "dependencyKind", "missingId", "ownerMemoryId", "ownerStream", "requiredRef", "recovery":
		return s.nullOrString()
	case "requiredSelectors":
		return s.null() || s.byte('[') && s.sequence(']', s.nullOrString)
	case "measurements":
		return s.null() || s.byte('{') && s.sequence('}', s.measurementMember)
	}
	return false
}

func (s *outcomeScanner) measurementMember() bool {
	key, ok := s.key()
	if !ok {
		return false
	}
	switch string(key) {
	case "Events", "Objects", "LargestObjectBytes", "LargestAttachmentBytes", "TotalBytes":
		return s.null() || s.integer()
	}
	return false
}

func (s *outcomeScanner) nullOrString() bool { return s.null() || s.str() }

// str reads a JSON string. It accepts the escapes the JSON grammar defines and
// any other byte from 0x20 up, as the general decoder does.
func (s *outcomeScanner) str() bool {
	if !s.byte('"') {
		return false
	}
	for s.i < len(s.b) {
		switch c := s.b[s.i]; {
		case c == '"':
			s.i++
			return true
		case c < 0x20:
			return false
		case c == '\\':
			s.i++
			if s.i >= len(s.b) {
				return false
			}
			switch s.b[s.i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				s.i++
			case 'u':
				if len(s.b)-s.i < 5 {
					return false
				}
				for _, h := range s.b[s.i+1 : s.i+5] {
					if !(h >= '0' && h <= '9' || h >= 'a' && h <= 'f' || h >= 'A' && h <= 'F') {
						return false
					}
				}
				s.i += 5
			default:
				return false
			}
		default:
			s.i++
		}
	}
	return false
}

// integer reads -?(0|[1-9][0-9]*) and accepts it only if an int64 holds it. A
// number the general decoder would reject for its size or its form is not
// accepted here, so it reaches that decoder.
func (s *outcomeScanner) integer() bool {
	negative := s.byte('-')
	if s.byte('0') {
		return true
	}
	start := s.i
	var value uint64
	for s.i < len(s.b) && s.b[s.i] >= '0' && s.b[s.i] <= '9' {
		if s.i-start >= 19 {
			return false
		}
		value = value*10 + uint64(s.b[s.i]-'0')
		s.i++
	}
	limit := uint64(math.MaxInt64)
	if negative {
		limit++
	}
	return s.i > start && value <= limit
}

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) && (data[i] == ' ' || data[i] == '\t' || data[i] == '\n' || data[i] == '\r') {
		i++
	}
	return i
}

// skipJSONString returns the index after the string starting at i, or -1.
func skipJSONString(data []byte, i int) int {
	if i >= len(data) || data[i] != '"' {
		return -1
	}
	for i++; i < len(data); i++ {
		switch data[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return -1
}

// skipJSONValue returns the index after the value starting at i, or -1. It
// skips nested objects and arrays by depth; it does not validate them.
func skipJSONValue(data []byte, i int) int {
	if i >= len(data) {
		return -1
	}
	switch data[i] {
	case '"':
		return skipJSONString(data, i)
	case '{', '[':
		depth := 0
		for i < len(data) {
			switch data[i] {
			case '"':
				i = skipJSONString(data, i)
				if i < 0 {
					return -1
				}
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return -1
	}
	start := i
	for i < len(data) && data[i] != ',' && data[i] != '}' && data[i] != ']' && data[i] != ' ' && data[i] != '\t' && data[i] != '\n' && data[i] != '\r' {
		i++
	}
	if i == start {
		return -1
	}
	return i
}
