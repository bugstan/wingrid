package measure

// Pure logic for GPU usage (PDH counter \GPU Engine(*)\Utilization Percentage): parsing instance names and summing by process tree.

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// GPUInstance is an instance of the GPU Engine counter, such as
// pid_1234_luid_0x00000000_0x0000D1B6_phys_0_eng_0_engtype_3D.
type GPUInstance struct {
	PID     uint32
	Engine  string // luid + phys + eng, identifies one engine
	EngType string // 3D / Copy / VideoDecode / Compute_0 and so on
}

// ParseGPUInstance parses an instance name.
func ParseGPUInstance(name string) (GPUInstance, bool) {
	rest, ok := strings.CutPrefix(name, "pid_")
	if !ok {
		return GPUInstance{}, false
	}
	pidS, rest, ok := strings.Cut(rest, "_")
	if !ok {
		return GPUInstance{}, false
	}
	pid, err := strconv.ParseUint(pidS, 10, 32)
	if err != nil {
		return GPUInstance{}, false
	}
	eng, typ, ok := strings.Cut(rest, "_engtype_")
	if !ok || typ == "" {
		return GPUInstance{}, false
	}
	return GPUInstance{PID: uint32(pid), Engine: eng, EngType: typ}, true
}

// GPUSample is the sample of one second: counter instance name → usage in percent.
type GPUSample map[string]float64

// GPUStats sums up one type of engine.
type GPUStats struct {
	Avg    float64   `json:"avg"`
	Peak   float64   `json:"peak"`
	Series []float64 `json:"series"` // value of each second
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// AggregateGPU sums by process tree: for each second the usage of the processes in the tree is added up per engine, and
// the largest engine of a type counts (as Task Manager does), then average and peak over the seconds are computed.
// Engine types that never appear are left out; "all" is the largest of all types in each second.
func AggregateGPU(samples []GPUSample, pids map[uint32]bool) map[string]GPUStats {
	types := map[string]bool{}
	perSec := make([]map[string]float64, len(samples))
	for i, s := range samples {
		eng := map[string]float64{}
		engType := map[string]string{}
		for name, v := range s {
			gi, ok := ParseGPUInstance(name)
			if !ok || !pids[gi.PID] {
				continue
			}
			eng[gi.Engine+"|"+gi.EngType] += v
			engType[gi.Engine+"|"+gi.EngType] = gi.EngType
		}
		m := map[string]float64{}
		for k, v := range eng {
			t := engType[k]
			types[t] = true
			m[t] = math.Max(m[t], math.Min(v, 100))
		}
		perSec[i] = m
	}
	out := map[string]GPUStats{}
	names := make([]string, 0, len(types))
	for t := range types {
		names = append(names, t)
	}
	sort.Strings(names)
	all := make([]float64, len(samples))
	for _, t := range names {
		st := GPUStats{Series: make([]float64, len(samples))}
		sum := 0.0
		for i, m := range perSec {
			v := m[t]
			st.Series[i] = round2(v)
			sum += v
			st.Peak = math.Max(st.Peak, v)
			all[i] = math.Max(all[i], v)
		}
		if len(samples) > 0 {
			st.Avg = round2(sum / float64(len(samples)))
		}
		st.Peak = round2(st.Peak)
		out[t] = st
	}
	if len(samples) > 0 {
		st := GPUStats{Series: make([]float64, len(all))}
		sum := 0.0
		for i, v := range all {
			st.Series[i] = round2(v)
			sum += v
			st.Peak = math.Max(st.Peak, v)
		}
		st.Avg, st.Peak = round2(sum/float64(len(all))), round2(st.Peak)
		out["all"] = st
	}
	return out
}

// ProcessTree returns root and all its descendants (parent maps PID → parent PID).
func ProcessTree(root uint32, parent map[uint32]uint32) map[uint32]bool {
	tree := map[uint32]bool{root: true}
	for changed := true; changed; {
		changed = false
		for pid, pp := range parent {
			if !tree[pid] && tree[pp] && pid != pp {
				tree[pid], changed = true, true
			}
		}
	}
	return tree
}
