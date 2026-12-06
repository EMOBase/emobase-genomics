package uploadspec

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
)

// selectInDefaultSession decides whether a track is shown the first time
// someone opens its assembly in JBrowse2. A value the server cannot read must be
// rejected, not read as false: the upload would otherwise succeed with the track
// left out of the default session, and nothing would say why. Spreadsheet
// values (TRUE) and stray spaces are still read, since they mean what they say.
func TestSelectInDefaultSession(t *testing.T) {
	cases := []struct {
		value   string
		want    bool
		invalid bool
	}{
		{value: "", want: false},
		{value: "true", want: true},
		{value: "false", want: false},
		{value: "TRUE", want: true},
		{value: "False", want: false},
		{value: " true ", want: true},
		{value: "yes", invalid: true},
		{value: "on", invalid: true},
		{value: "x", invalid: true},
	}
	asm := uint64(7)
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			meta := map[string]string{"trackName": "Coverage", "selectInDefaultSession": tc.value}

			err := ValidateJBrowseTrackMeta(meta)
			if tc.invalid != (err != nil) {
				t.Fatalf("ValidateJBrowseTrackMeta(%q) error = %v, want invalid=%v", tc.value, err, tc.invalid)
			}

			job, err := NewJBrowseTrackJob(1, &asm, "f1", "/uploads/f1.bw.gz", meta)
			if tc.invalid {
				if err == nil {
					t.Fatalf("NewJBrowseTrackJob(%q) built a job, want an error", tc.value)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var p jobpayload.JBrowseTrackPayload
			if err := json.Unmarshal(*job.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.SelectInDefaultSession != tc.want {
				t.Errorf("selectInDefaultSession %q read as %v, want %v", tc.value, p.SelectInDefaultSession, tc.want)
			}
		})
	}
}

// textIndex makes a track findable from JBrowse2's search box. jbrowse text-index
// reads only GFF3 and VCF tracks and fails on any other, after the track has
// already been added, so the job would fail and leave the version in error. Such
// a request must be refused at upload instead, like a value the server cannot
// read. Bundle rows name plain files (t1.gff) and JBrowse2 reads the extension
// in any case, so those still count as GFF3.
func TestTextIndex(t *testing.T) {
	cases := []struct {
		fileName string
		value    string
		want     bool
		invalid  bool
	}{
		{fileName: "coverage.bw.gz", value: "", want: false},
		{fileName: "coverage.bw.gz", value: "false", want: false},
		{fileName: "genes.gff3.gz", value: "true", want: true},
		{fileName: "genes.gff.gzip", value: "TRUE", want: true},
		{fileName: "variants.vcf.gz", value: " true ", want: true},
		{fileName: "t1.gff", value: "true", want: true},
		{fileName: "GENES.GFF.gz", value: "true", want: true},
		{fileName: "genes.gff3.gz", value: "yes", invalid: true},
		{fileName: "coverage.bw.gz", value: "true", invalid: true},
		{fileName: "peaks.bed.gz", value: "true", invalid: true},
		{fileName: "reads.bam", value: "true", invalid: true},
	}
	asm := uint64(7)
	for _, tc := range cases {
		t.Run(tc.fileName+"="+tc.value, func(t *testing.T) {
			meta := map[string]string{"trackName": "T", "fileName": tc.fileName, "textIndex": tc.value}

			err := ValidateJBrowseTrackMeta(meta)
			if tc.invalid {
				if err == nil {
					t.Fatalf("ValidateJBrowseTrackMeta accepted textIndex %q for %s", tc.value, tc.fileName)
				}
				if !strings.Contains(err.Error(), "textIndex") {
					t.Errorf("error %q does not name textIndex", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			job, err := NewJBrowseTrackJob(1, &asm, "f1", "/uploads/"+tc.fileName, meta)
			if err != nil {
				t.Fatal(err)
			}
			var p jobpayload.JBrowseTrackPayload
			if err := json.Unmarshal(*job.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.TextIndex != tc.want {
				t.Errorf("textIndex %q read as %v, want %v", tc.value, p.TextIndex, tc.want)
			}
		})
	}
}
