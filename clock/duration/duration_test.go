// SPDX-License-Identifier: BSD-3-Clause

package duration

import (
	"encoding/json/v2"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestDuration(t *testing.T) {
	form := regexp.MustCompile(Pattern)
	for text, d := range map[string]time.Duration{
		"0s": 0, "10s": 10 * time.Second, "20m": 20 * time.Minute, "10h": 10 * time.Hour, "1m30s": 90 * time.Second,
		"-1m30s": -90 * time.Second, "50m": 50 * time.Minute, "-1.5us": -1500,
		"1h0m5s": time.Hour + 5*time.Second, "1h30m": 90 * time.Minute,
		"20ms": 20 * time.Millisecond,
		"1.5s": 1500 * time.Millisecond, "190.076us": 190076, "1m0.25s": time.Minute + 250*time.Millisecond,
	} {
		b, err := json.Marshal(Of(d))
		if err != nil || string(b) != `"`+text+`"` {
			t.Errorf("%v is %s, %v; want %s", d, b, err, text)
		}
		if !form.MatchString(text) {
			t.Errorf("the schema does not allow %s", text)
		}
		var again Duration
		if err := json.Unmarshal(b, &again); err != nil || again.Duration != d {
			t.Errorf("%s is read as %v, %v", b, again, err)
		}
	}
	for text, want := range map[string]string{"1h0m0s": "1h", "90m": "1h30m", "0": "0s", "+.5h": "30m", "1\u00b5s": "1us"} {
		var is Duration
		if err := is.UnmarshalText([]byte(text)); err != nil || is.String() != want {
			t.Errorf("%s is written %s, %v; want %s", text, is, err, want)
		}
	}
	for _, text := range []string{`""`, `"10"`, `"soon"`, `"10 s"`, `"1d"`, `10`, `true`, `"3000000h"`} {
		is := Duration{7}
		if err := json.Unmarshal([]byte(text), &is); err == nil || is.Duration != 7 {
			t.Errorf("%s is read as %v, %v", text, is, err)
		}
		if long := text == `"3000000h"`; form.MatchString(strings.Trim(text, `"`)) != long {
			t.Errorf("the schema allows %s: %v", text, !long)
		}
	}
}

func FuzzDuration(f *testing.F) {
	for _, text := range []string{"1m30s", "-20ms", "1h0m0s", "0.0000000001s", "2562047h47m16.854775807s", "0", "+.5h",
		"1.us", "10", ""} {
		f.Add(text)
	}
	form := regexp.MustCompile(Pattern)
	f.Fuzz(func(t *testing.T, text string) {
		var is, again Duration
		if is.UnmarshalText([]byte(text)) != nil {
			return
		}
		if !form.MatchString(text) && isASCII(text) {
			t.Errorf("%q is taken, and the schema does not allow it", text)
		}
		b, err := is.MarshalText()
		if err != nil || again.UnmarshalText(b) != nil || again != is {
			t.Errorf("%q is %d, written %q and then %d", text, is.Duration, b, again.Duration)
		}
	})
}

func isASCII(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool { return r > 127 })
}
