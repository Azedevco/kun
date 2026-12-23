package adb

import "testing"

func TestParseDevices(t *testing.T) {
	d := ParseDevices("List of devices attached\nABC123  device usb:1-2 product:p model:Pixel_9 device:d transport_id:1\nemulator-5554\toffline\nXYZ no permissions (missing udev rules?); see [http://x]\nQ unauthorized transport_id:3\n\n")
	if len(d) != 4 || !d[0].Ready() || d[0].Model != "Pixel 9" || d[1].Ready() || !d[1].Emulator() || d[2].State != "no permissions" || d[3].State != "unauthorized" {
		t.Errorf("%+v", d)
	}
}

func TestResumedActivity(t *testing.T) {
	dump := "  mLastPausedActivity: ActivityRecord{1 u0 com.x/.Old t1}\n  topResumedActivity=ActivityRecord{af u0 com.x/.ui.Main$Inner t12}\n"
	if got := ResumedActivity(dump, "com.x"); got != "com.x/.ui.Main$Inner" {
		t.Error(got)
	}
	if got := ResumedActivity(dump, "com.xy"); got != "" {
		t.Error(got)
	}
}
