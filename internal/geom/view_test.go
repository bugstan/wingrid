package geom

import "testing"

// The expected values are innerWidth × innerHeight of real Chrome windows. An estimate may be at most 2 pixels smaller than measured but never larger, or a slot would not fit the required viewport.
func TestViewportOfMeasured(t *testing.T) {
	t.Cleanup(func() {
		if err := SetView(DefaultDeviceScale, DefaultViewportW, DefaultViewportH); err != nil {
			t.Error(err)
		}
	})
	for _, c := range []struct {
		scale        float64
		w, h         int
		wantW, wantH int
	}{
		{1, 423, 1392, 421, 1360},
		{1, 1278, 1392, 1276, 1360},
		{1.25, 508, 1392, 404, 1082},
		{1.5, 637, 1392, 420, 896},
		{1.5, 637, 1528, 422, 988}, // monitor scale 150%
		{1.75, 637, 1392, 359, 764},
		{2, 637, 1392, 313, 664},
		{3, 637, 1392, 205, 432},
	} {
		if err := SetView(c.scale, 200, 300); err != nil {
			t.Fatal(err)
		}
		v := ViewportOf(c.w, c.h)
		if dw, dh := c.wantW-v.W, c.wantH-v.H; dw < 0 || dw > 2 || dh < 0 || dh > 2 {
			t.Errorf("scale %v %dx%d: estimated %dx%d, measured %dx%d", c.scale, c.w, c.h, v.W, v.H, c.wantW, c.wantH)
		}
	}
}
