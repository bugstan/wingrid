package measure

import (
	"reflect"
	"testing"
)

func TestParseGPUInstance(t *testing.T) {
	gi, ok := ParseGPUInstance("pid_1234_luid_0x00000000_0x0000D1B6_phys_0_eng_0_engtype_3D")
	if !ok || gi.PID != 1234 || gi.Engine != "luid_0x00000000_0x0000D1B6_phys_0_eng_0" || gi.EngType != "3D" {
		t.Fatalf("%+v %v", gi, ok)
	}
	if gi, ok := ParseGPUInstance("pid_7_luid_0x0_0x1_phys_0_eng_5_engtype_Compute_0"); !ok || gi.EngType != "Compute_0" {
		t.Errorf("%+v", gi)
	}
	for _, bad := range []string{"_Total", "pid_x_luid", "pid_1_luid_0x0_phys_0_eng_0"} {
		if _, ok := ParseGPUInstance(bad); ok {
			t.Errorf("%s should fail to parse", bad)
		}
	}
}

func TestAggregateGPU(t *testing.T) {
	const e0 = "luid_0x0_0x1_phys_0_eng_0_engtype_3D"
	const e1 = "luid_0x0_0x1_phys_0_eng_1_engtype_3D"
	const cp = "luid_0x0_0x1_phys_0_eng_2_engtype_Copy"
	samples := []GPUSample{
		{"pid_10_" + e0: 10, "pid_11_" + e0: 20, "pid_11_" + e1: 5, "pid_99_" + e0: 70, "pid_11_" + cp: 2},
		{"pid_10_" + e0: 0, "pid_11_" + e0: 40, "pid_11_" + e1: 60},
	}
	got := AggregateGPU(samples, map[uint32]bool{10: true, 11: true})
	want := map[string]GPUStats{
		"3D":   {Avg: 45, Peak: 60, Series: []float64{30, 60}}, // processes on one engine are added up (10+20), the largest engine of a type counts
		"Copy": {Avg: 1, Peak: 2, Series: []float64{2, 0}},
		"all":  {Avg: 45, Peak: 60, Series: []float64{30, 60}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%+v\nwant\n%+v", got, want)
	}
	if len(AggregateGPU(nil, nil)) != 0 {
		t.Error("should be empty without samples")
	}
}

func TestProcessTree(t *testing.T) {
	parent := map[uint32]uint32{10: 1, 11: 10, 12: 11, 13: 10, 20: 1, 21: 20}
	got := ProcessTree(10, parent)
	if !reflect.DeepEqual(got, map[uint32]bool{10: true, 11: true, 12: true, 13: true}) {
		t.Errorf("%v", got)
	}
}
