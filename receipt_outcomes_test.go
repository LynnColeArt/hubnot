package main

import (
	"encoding/json"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// A receipt written by hn lists its outcomes in the layout json.MarshalIndent
// gives ReplicationOutcome. Reading the acceptance state must not run the
// general decoder over each of those outcomes: on the measured live clone that
// decoder spent 32 s of CPU per process on 1.6 GB of receipts the acceptance
// state never looks into.
func TestReplicationJournalReadsHnWrittenOutcomesWithoutTheGeneralDecoder(t *testing.T) {
	gitDir := t.TempDir()
	richOutcome := ReplicationOutcome{
		Kind: replicationMemory, ID: "stream \"quoted\" \\ \u00e9 \u2603", Status: replicationDependencyMissing,
		Diagnostic: "line one\nline two\ttab </script> \u2028", DependencyKind: "actor", MissingID: strings.Repeat("a", 64),
		OwnerMemoryID: "m", OwnerStream: "s", RequiredRef: "refs/hn/x", RequiredSelectors: []string{"a", "b\"c"}, Recovery: "fetch more",
		Measurements: ReplicationMeasurements{Events: 1 << 40, Objects: -3, LargestObjectBytes: 9, LargestAttachmentBytes: 0, TotalBytes: 9223372036854775807},
	}
	for index := 0; index < 5; index++ {
		record := completeSyntheticReceipt(index, 30)
		record.Outcomes = append(record.Outcomes, richOutcome, ReplicationOutcome{})
		writeSyntheticReceipt(t, gitDir, record)
	}
	before := replicationOutcomeStrictValidations.Load()
	records, err := loadReplicationTransactionRecords(gitDir)
	if err != nil || len(records) != 5 {
		t.Fatalf("records=%d err=%v", len(records), err)
	}
	if got := replicationOutcomeStrictValidations.Load() - before; got != 0 {
		t.Fatalf("%d receipts went through the general outcome decoder, want 0", got)
	}
	// The scanner must give the record the general decoder gives.
	for _, record := range records {
		encoded, err := readPrivateFileBounded(replicationTransactionsPath(gitDir)+"/"+record.ID+".json", maxReplicationStateBytes)
		if err != nil {
			t.Fatal(err)
		}
		reference, err := decodeReplicationReceiptStrict(encoded, "reference")
		if err != nil || !reflect.DeepEqual(reference, record) {
			t.Fatalf("receipt %s differs from the reference decode: err=%v\n got %#v\nwant %#v", record.ID, err, record, reference)
		}
	}
}

// Outcome layouts hn does not write still load when the general decoder
// accepts them, and still fail when it does not.
func TestReplicationJournalOutcomesOutsideTheWrittenLayoutKeepTheGeneralVerdict(t *testing.T) {
	good := `{"kind":"actor","id":"a","status":"promoted","measurements":{}}`
	cases := map[string]struct {
		outcomes string
		ok       bool
	}{
		"upper-case key":        {`[{"Kind":"actor","ID":"a","STATUS":"promoted","measurements":{}}]`, true},
		"escaped key":           {`[{"k\u0069nd":"actor","id":"a","status":"promoted","measurements":{}}]`, true},
		"fractional number":     {`[{"kind":"a","id":"a","status":"s","measurements":{"Events":1.5}}]`, false},
		"exponent number":       {`[{"kind":"a","id":"a","status":"s","measurements":{"Events":1e3}}]`, false},
		"overflowing number":    {`[{"kind":"a","id":"a","status":"s","measurements":{"Events":9223372036854775808}}]`, false},
		"leading zero":          {`[{"kind":"a","id":"a","status":"s","measurements":{"Events":01}}]`, false},
		"null elements":         {`[null,` + good + `,null]`, true},
		"null fields":           {`[{"kind":null,"id":null,"status":null,"measurements":null,"requiredSelectors":null}]`, true},
		"null selector":         {`[{"requiredSelectors":["a",null]}]`, true},
		"selector wrong type":   {`[{"requiredSelectors":[1]}]`, false},
		"unexported field name": {`[{"request":{}}]`, false},
		"duplicate key":         {`[{"kind":"a","kind":"b"}]`, true},
		"duplicate key bad":     {`[{"kind":"a","kind":3}]`, false},
		"trailing comma":        {`[` + good + `,]`, false},
		"bad escape":            {`[{"kind":"\x"}]`, false},
		"short unicode escape":  {`[{"kind":"\u12"}]`, false},
		"control character":     {"[{\"kind\":\"a\nb\"}]", false},
		"unterminated string":   {`[{"kind":"abc}]`, false},
		"bare word":             {`[{"kind":nul}]`, false},
		"object not list":       {good, false},
		"string not list":       {`"x"`, false},
		"empty object element":  {`[{}]`, true},
		"nested garbage":        {`[{"measurements":{"Events":{"a":1}}}]`, false},
		"invalid utf8 string":   {"[{\"kind\":\"\xff\xfe\"}]", true},
		"extra closing":         {`[` + good + `]]`, false},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			objects := `["` + syntheticObject(1) + `"]`
			receipt := `{"version":2,"id":"txn-x","remote":"hub","state":"complete","outcomes":` + test.outcomes +
				`,"pendingObjects":` + objects + `,"acceptedObjects":` + objects + `}`
			before := replicationOutcomeStrictValidations.Load()
			_, err := decodeReplicationReceiptWithoutOutcomes([]byte(receipt), "receipt")
			if general := name == "upper-case key" || name == "escaped key"; general && replicationOutcomeStrictValidations.Load() == before {
				t.Fatal("a layout hn does not write skipped the general decoder")
			}
			if (err == nil) != test.ok {
				t.Fatalf("err=%v, want ok=%v", err, test.ok)
			}
			if _, reference := decodeReplicationReceiptStrict([]byte(receipt), "receipt"); (reference == nil) != test.ok {
				t.Fatalf("test expectation disagrees with the general decoder: %v", reference)
			}
		})
	}
}

// The scanner accepts only receipts that the general decoder accepts, with the
// same record, for arbitrary damage to a receipt.
func TestReplicationReceiptScannerAgreesWithGeneralDecoderOnDamagedReceipts(t *testing.T) {
	base := completeSyntheticReceipt(3, 4)
	base.Outcomes = append(base.Outcomes, ReplicationOutcome{Kind: replicationMemory, ID: "s\u00e9", Status: "x", Diagnostic: "d\"q", RequiredSelectors: []string{"p"}, Measurements: ReplicationMeasurements{Events: 5}})
	seeds := make([][]byte, 0, 2)
	for _, indent := range []bool{true, false} {
		var encoded []byte
		var err error
		if indent {
			encoded, err = json.MarshalIndent(base, "", "  ")
		} else {
			encoded, err = json.Marshal(base)
		}
		if err != nil {
			t.Fatal(err)
		}
		seeds = append(seeds, append(encoded, '\n'))
	}
	random := rand.New(rand.NewSource(20261218))
	alphabet := []byte("{}[]\":,\\ \n01-.eEntlufsa\x00\xff/")
	iterations := 60000
	if testing.Short() {
		iterations = 6000
	}
	accepted := 0
	for iteration := 0; iteration < iterations; iteration++ {
		damaged := append([]byte(nil), seeds[iteration%len(seeds)]...)
		for edits := 1 + random.Intn(3); edits > 0; edits-- {
			position := random.Intn(len(damaged))
			switch random.Intn(4) {
			case 0:
				damaged[position] = alphabet[random.Intn(len(alphabet))]
			case 1:
				damaged = append(damaged[:position], damaged[position+1:]...)
			case 2:
				damaged = append(damaged[:position], append([]byte{alphabet[random.Intn(len(alphabet))]}, damaged[position:]...)...)
			default:
				end := position + random.Intn(12)
				if end > len(damaged) {
					end = len(damaged)
				}
				damaged = append(damaged[:position], damaged[end:]...)
			}
			if len(damaged) == 0 {
				damaged = []byte("x")
			}
		}
		got, gotErr := decodeReplicationReceiptWithoutOutcomes(damaged, "receipt")
		want, wantErr := decodeReplicationReceiptStrict(damaged, "receipt")
		if (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("verdict differs for %q: scanner err=%v, general decoder err=%v", damaged, gotErr, wantErr)
		}
		if gotErr == nil {
			accepted++
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("record differs for %q:\n got %#v\nwant %#v", damaged, got, want)
			}
		}
	}
	if accepted == 0 || accepted == iterations {
		t.Fatalf("damage corpus is degenerate: %d of %d accepted", accepted, iterations)
	}
}

func benchmarkReceiptDecode(b *testing.B, decode func([]byte, string) (replicationTransactionRecord, error)) {
	record := completeSyntheticReceipt(1, 5000)
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(encoded)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := decode(encoded, "receipt"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReceiptDecodeGeneral(b *testing.B) {
	benchmarkReceiptDecode(b, decodeReplicationReceiptStrict)
}

func BenchmarkReceiptDecodeScanner(b *testing.B) {
	benchmarkReceiptDecode(b, decodeReplicationReceiptWithoutOutcomes)
}
