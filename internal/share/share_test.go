package share

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

func TestRoundTrip(t *testing.T) {
	b, err := os.ReadFile("../../testdata/payloads/h200-sxm-8gpu-dryrun.json")
	if err != nil {
		t.Fatal(err)
	}
	var sub v1alpha1.Submission
	if err := json.Unmarshal(b, &sub); err != nil {
		t.Fatal(err)
	}
	v, err := FromSubmission(&sub)
	if err != nil {
		t.Fatal(err)
	}
	link, err := URL("https://torus.example/v1/submissions", v)
	if err != nil {
		t.Fatal(err)
	}
	base, frag, ok := strings.Cut(link, "#")
	if !ok || base != "https://torus.example/view" {
		t.Fatalf("link = %s", link)
	}
	if len(frag) > 8<<10 {
		t.Errorf("fragment is %d bytes; a single-node result should stay small", len(frag))
	}
	got, err := Decode(frag)
	if err != nil {
		t.Fatal(err)
	}
	if got.SKU != v.SKU || len(got.Runs) != len(v.Runs) || got.Runs[0].Rows[3] != v.Runs[0].Rows[3] {
		t.Errorf("round trip changed the view")
	}
	for _, leak := range []string{"digest", "serial", "uuid", "NCCL_"} {
		if j, _ := json.Marshal(got); strings.Contains(strings.ToLower(string(j)), strings.ToLower(leak)) {
			t.Errorf("view carries %q", leak)
		}
	}
}

func TestDecodeRejects(t *testing.T) {
	for _, frag := range []string{"", "!!!", strings.Repeat("A", MaxEncoded+1)} {
		if _, err := Decode(frag); err == nil {
			t.Errorf("Decode(%.10q) accepted", frag)
		}
	}
}
