package public

import (
	"testing"

	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

func TestSizeCharts(t *testing.T) {
	row := func(size int64, bus, us float64) v1alpha1.NCCLRow {
		return v1alpha1.NCCLRow{SizeBytes: size, OutOfPlace: v1alpha1.NCCLStat{BusBW: bus, TimeUS: us}}
	}
	runs := []v1alpha1.NCCLRun{
		{Op: "all_gather", Scope: "fabric", Rows: []v1alpha1.NCCLRow{row(8, 0, 20), row(1<<20, 50, 40), row(8<<30, 320, 50000)}},
		{Op: "all_reduce", Scope: "fabric", Rows: []v1alpha1.NCCLRow{row(8, 0, 25), row(1<<20, 80, 30), row(8<<30, 480, 40000)}},
		{Op: "all_reduce", Scope: "host", Rows: []v1alpha1.NCCLRow{row(8, 0, 10), row(8<<30, 480, 30000)}},
	}
	cs := sizeCharts(runs, 2)
	if len(cs) != 2 {
		t.Fatalf("got %d charts, want busbw and latency", len(cs))
	}
	for _, c := range cs {
		if len(c.Series) != 2 || c.Series[0].Op != "all_reduce" || c.Series[0].Slot != 1 {
			t.Errorf("%s: fabric series in fixed op order expected, got %+v", c.ID, c.Series)
		}
		if c.XTicks[0].Label != "8 B" {
			t.Errorf("%s: size axis should start at 8 B, got %q", c.ID, c.XTicks[0].Label)
		}
		if len(c.Hits) != 3 {
			t.Errorf("%s: want a readout per size, got %d", c.ID, len(c.Hits))
		}
	}
	if top, step := niceScale(489.3); top != 500 || step != 100 {
		t.Errorf("niceScale(489.3) = %v, %v", top, step)
	}
}
