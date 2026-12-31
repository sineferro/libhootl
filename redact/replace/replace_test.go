// SPDX-License-Identifier: BSD-3-Clause

package replace_test

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/hwid"
	"github.com/sineferro/libhootl/redact/replace"
)

const password = `Hq7&x/Q"z9'Wm`

// machine is a few values of an invented machine, and what stands in their place.
var machine = []replace.Value{
	replace.Text("serial", "RVB2K9Q7741", "XKD4M1T0093"),
	replace.Text("host", "rvhost07.lab.example", "alpha.site.invalid"),
	replace.Text("host", "rvhost07", "alpha"),
	replace.Text("user", "jplanted", "someone"),
	replace.Number("mac", "02005ea1b2c3", "0a11225a3344"),
	replace.Number("uuid", "5f1a6c3e9b2d4e7f8a01c2d3e4f5a6b7", "00112233445546778899aabbccddeeff"),
	replace.Address("ip", netip.MustParseAddr("198.51.100.17"), netip.MustParseAddr("192.0.2.5")),
	replace.Address("ip", netip.MustParseAddr("2001:db8::a1:7"), netip.MustParseAddr("2001:db8:ffff::9")),
	replace.Address("ip", netip.MustParseAddr("::ffff:203.0.113.9"), netip.MustParseAddr("::ffff:192.0.2.8")),
	replace.Secret("password", password),
	replace.Secret("password", "admin"),
	replace.Secret("password", "swordfish"),
	replace.Secret("token", "Zq4!"),
}

func replacer(t testing.TB, o replace.Options) *replace.Replacer {
	t.Helper()
	r, err := replace.New(machine, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func in64(t string) string { return base64.StdEncoding.EncodeToString([]byte(t)) }

func TestText(t *testing.T) {
	r := replacer(t, replace.Options{})
	for _, c := range []struct{ name, in, want string }{
		{"nothing known", "fan 3 at 40 % & up, see /redfish/v1/Chassis/1", "fan 3 at 40 % & up, see /redfish/v1/Chassis/1"},
		{"a serial number", "unit RVB2K9Q7741: ok", "unit XKD4M1T0093: ok"},
		{"in lower case", "unit rvb2k9q7741", "unit xkd4m1t0093"},
		{"glued to a letter", "unit XRVB2K9Q7741", "unit XRVB2K9Q7741"},
		{"the longest name wins", "at rvhost07.lab.example and rvhost07", "at alpha.site.invalid and alpha"},
		{"behind /home/", "open /home/jplanted/.ssh/config: denied", "open /home/someone/.ssh/config: denied"},
		{"behind /exports/", "mount /exports/rvhost07-data/a.iso", "mount /exports/alpha-data/a.iso"},
		{"in a Redfish path", "GET /redfish/v1/Chassis/RVB2K9Q7741/Power", "GET /redfish/v1/Chassis/XKD4M1T0093/Power"},

		{"a MAC address with colons", "eth0 02:00:5E:A1:B2:C3 up", "eth0 0A:11:22:5A:33:44 up"},
		{"with dashes", "02-00-5e-a1-b2-c3", "0a-11-22-5a-33-44"},
		{"with dots", "0200.5ea1.b2c3", "0a11.225a.3344"},
		{"bare, in a path", "/Ports/02005EA1B2C3/x", "/Ports/0A11225A3344/x"},
		{"in the name of an interface", "dev enx02005ea1b2c3", "dev enx0a11225a3344"},
		{"in more pairs", "80:00:02:00:5e:a1:b2:c3", "80:00:0a:11:22:5a:33:44"},
		{"with a digit behind it", "02:00:5e:a1:b2:c3d", "02:00:5e:a1:b2:c3d"},
		{"another address", "02:00:5e:a1:b2:c4", "02:00:5e:a1:b2:c4"},
		{"a GUID of it", "guid 0x02005efffea1b2c3", "guid 0x0a1122fffe5a3344"},
		{"the same, its bit turned", "0000:5eff:fea1:b2c3", "0811:22ff:fe5a:3344"},
		{"the third kind", "02005E0300A1B2C3", "0A112203005A3344"},
		{"in the serial number of a PCI Express device", "02-00-5e-ff-ff-a1-b2-c3", "0a-11-22-ff-ff-5a-33-44"},
		{"in a World Wide Name", "wwpn-0x100002005ea1b2c3 200002005ea1b2c3", "wwpn-0x10000a11225a3344 20000a11225a3344"},
		{"in groups of one", "1000-0200-5ea1-b2c3", "1000-0a11-225a-3344"},
		{"in other groups", "02_00_5e_a1_b2_c3 02.00.5e.a1.b2.c3 0200:5EA1:B2C3 02005e-a1b2c3",
			"0a_11_22_5a_33_44 0a.11.22.5a.33.44 0A11:225A:3344 0a1122-5a3344"},
		{"a GUID in halves", "02005eff-fea1b2c3", "0a1122ff-fe5a3344"},
		{"a UUID in pairs", "5f:1a:6c:3e:9b:2d:4e:7f:8a:01:c2:d3:e4:f5:a6:b7", "00:11:22:33:44:55:46:77:88:99:aa:bb:cc:dd:ee:ff"},
		{"a UUID", "GPU-5f1a6c3e-9b2d-4e7f-8a01-c2d3e4f5a6b7", "GPU-00112233-4455-4677-8899-aabbccddeeff"},

		{"an address", "from 198.51.100.17:443", "from 192.0.2.5:443"},
		{"with zeros", "198.051.100.017", "192.000.002.005"},
		{"in a longer number", "1.198.51.100.17", "1.198.51.100.17"},
		{"in one of IPv6", "::ffff:198.51.100.17", "::ffff:192.0.2.5"},
		{"known as one of IPv6", "at 203.0.113.9 or ::ffff:203.0.113.9", "at 192.0.2.8 or ::ffff:192.0.2.8"},
		{"of IPv6", "[2001:db8::a1:7]:443", "[2001:db8:ffff::9]:443"},
		{"with all zeros", "2001:0DB8:0000:0000:0000:0000:00A1:0007", "2001:0DB8:FFFF:0000:0000:0000:0000:0009"},
		{"without them", "2001:db8:0:0:0:0:a1:7", "2001:db8:ffff:0:0:0:0:9"},
		{"after a label", "addr:2001:db8::a1:7", "addr:2001:db8:ffff::9"},

		{"escaped for a URL", "/x/RVB2K9Q7741%2F02%3A00%3A5e%3Aa1%3Ab2%3Ac3", "/x/XKD4M1T0093%2F0a%3A11%3A22%3A5a%3A33%3A44"},
		{"its escapes in lower case", "/x/02%3a00%3a5e%3aa1%3ab2%3ac3", "/x/0a%3a11%3a22%3a5a%3a33%3a44"},
		{"escaped twice", "/x%252F02%253A00%253A5e%253Aa1%253Ab2%253Ac3", "/x%252F0a%253A11%253A22%253A5a%253A33%253A44"},
		{"behind an escape of JSON", `line\nRVB2K9Q7741\trvhost07`, `line\nXKD4M1T0093\talpha`},
		{"a letter escaped", `\u0052VB2K9Q7741`, "XKD4M1T0093"},
		{"in HTML", "&#82;VB2K9Q7741&nbsp;&lt;rvhost07&gt;", "XKD4M1T0093&nbsp;&lt;alpha&gt;"},

		{"text in base64", in64("unit RVB2K9Q7741 is up"), in64("unit XKD4M1T0093 is up")},
		{"in the alphabet of URLs", base64.RawURLEncoding.EncodeToString([]byte("?>?>?> RVB2K9Q7741")),
			base64.RawURLEncoding.EncodeToString([]byte("?>?>?> XKD4M1T0093"))},
		{"behind a path", "/api/" + in64("unit RVB2K9Q7741 is up"), "/api/" + in64("unit XKD4M1T0093 is up")},
		{"base64 in base64", in64("x " + in64("at rvhost07")), in64("x " + in64("at alpha"))},
		{"deeper it is hidden", in64("x " + in64("y "+in64("at rvhost07."))), in64("x " + in64("y <redacted:16>"))},
		{"base64 of bytes", in64("\x01\x02\xff RVB2K9Q7741 \xfe"), "<redacted:24>"},
		{"base64 that no encoder writes", "is YSBydmhvc3QwNyBiCh== so", "is <redacted:20> so"},
		{"a dump", "raw 52 56 42 32 4b 39 51 37 37 34 31 00", "raw <redacted:35>"},
		{"a MAC address in a dump", "raw 01 02 00 5e a1 b2 c3 00", "raw <redacted:23>"},
		{"an address in decimal", "bytes 198, 51, 100, 17", "bytes <redacted:16>"},

		{"a password", "set " + password + " now", "set <redacted:13> now"},
		{"glued", "PASS" + password + "x", "PASS<redacted:13>x"},
		{"escaped", "?p=" + url.QueryEscape(password), "?p=" + url.QueryEscape("<redacted:13>")},
		{"in hex", hex.EncodeToString([]byte(password)), "<redacted:26>"},
		{"in base64, alone", in64(password), "<redacted:20>"},
		{"in base64, in a login", "Basic " + in64("root:"+password), "Basic " + in64("root:<redacted:13>")},
		{"a short one that is no word", "is Zq4! set", "is <redacted:4> set"},
		{"a word that no log is full of", "is swordfish.", "is <redacted:9>."},
		{"a login", "ftp://bob:x@h/a?t=5", "ftp://<redacted:3>:<redacted:1>@h/a?t=<redacted:1>"},
		{"a private key", "k -----BEGIN PRIVATE KEY-----\nMII\n-----END PRIVATE KEY----- e", "k <redacted:57> e"},

		{"an ordinary word in a line", "Admin login successful", "Admin login successful"},
		{"as a role", "/Roles/admin is admin", "/Roles/admin is admin"},
		{"as an option", "ipmitool -U admin -P admin sdr", "ipmitool -U admin -P <redacted:5> sdr"},
		{"by its name", "user=admin password=admin", "user=admin password=<redacted:5>"},
		{"in a URL", "http://admin:admin@h/", "http://<redacted:5>:<redacted:5>@h/"},
		{"in a login in base64", "Basic " + in64("admin:admin"), "Basic " + in64("admin:<redacted:5>")},
	} {
		got := r.Text(c.in)
		if got.Text != c.want {
			t.Errorf("%s: %q became %q, want %q", c.name, c.in, got.Text, c.want)
		}
		if again := r.Text(got.Text); again.Text != got.Text {
			t.Errorf("%s: %q became %q when read again", c.name, got.Text, again.Text)
		}
		if (got.Text != c.in) != (len(got.Replaced) > 0) {
			t.Errorf("%s: %q became %q and %d places are told", c.name, c.in, got.Text, len(got.Replaced))
		}
	}
}

// An entity may lack its ; and the text behind it is none of it.
func TestOpenEntity(t *testing.T) {
	r := replacer(t, replace.Options{})
	for in, want := range map[string]string{"&lt rvhost07 ;": "&lt alpha ;", "&bne; rvhost07": "&bne; alpha",
		"&#45rvhost07;&lt;rvhost07": "&#45rvhost07;&lt;alpha"} {
		if got := r.Text(in).Text; got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestOverlaps(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Text("a", "ROOM 12", "MOOD 34"), replace.Text("b", "12-5678", "98-7654"),
		replace.Text("c", "abc", "zz abc")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"in ROOM 12-5678 now": "in MOOD 3498-7654 now",
		"in ROOM 12 now":      "in MOOD 34 now",
		"abc x":               "zz abc x", // what was written is not read again
		"%61bc":               "zz%20abc",
	} {
		if got := r.Text(in).Text; got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestPlaceholderStays(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Number("mac", "000000000000", "0a11225a3344")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Text("00:00:00:00:00:00").Text; got != "00:00:00:00:00:00" {
		t.Errorf("became %q", got)
	}
}

func TestSecretInLogin(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Secret("password", "P@ss/word")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"echo ops:P@ss/word now": "echo <redacted:13> now",
		"echo P@ss/word":         "echo <redacted:9>",
	} {
		if got := r.Text(in).Text; got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestOtherWritings(t *testing.T) {
	host := replace.Text("host", "rvhost07.example", "alpha.example", "ldaps://rvhost07.example:636", "")
	r, err := replace.New([]replace.Value{host}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := r.Text("at ldaps://rvhost07.example:636 and RVHOST07.EXAMPLE")
	if got.Text != "at alpha.example and ALPHA.EXAMPLE" || len(got.Replaced) != 2 || got.Replaced[0].Value != 0 ||
		got.Replaced[1].Value != 0 {
		t.Errorf("became %q with %+v", got.Text, got.Replaced)
	}
}

func TestLeft(t *testing.T) {
	keep := func(text string) func(replace.Found) bool {
		return func(f replace.Found) bool { return strings.HasPrefix(text[f.Start:], "rvhost07") }
	}
	r := replacer(t, replace.Options{Keep: keep})
	for in, want := range map[string]struct {
		why  replace.Why
		at   int
		size int
	}{
		"xRVB2K9Q7741":           {replace.Glued, 1, 11},
		"on rvhost07 now":        {replace.Kept, 3, 8},
		"Admin login":            {replace.Word, 0, 5},
		"x02005ea1b2c3":          {replace.Glued, 1, 12},
		"x0x02005ea1b2c3":        {replace.Glued, 1, 14},
		`\u0078RVB2K9Q7741`:      {replace.Glued, 6, 11},
		"swordfishes":            {replace.Glued, 0, 9},
		in64("a rvhost07 and b"): {replace.Kept, 2, 8},
	} {
		got := r.Text(in)
		if got.Text != in || len(got.Left) != 1 || got.Left[0].Why != want.why || got.Left[0].Start != want.at ||
			got.Left[0].End != want.at+want.size {
			t.Errorf("%q became %q and leaves %+v, want %+v", in, got.Text, got.Left, want)
		}
	}
	// What is left is told beside what is replaced, wherever that stands, and in one run of base64 too.
	for _, in := range []string{"RVB2K9Q7741 of Admin", "Admin of RVB2K9Q7741", in64("RVB2K9Q7741 of Admin")} {
		if got := r.Text(in); len(got.Replaced) != 1 || len(got.Left) != 1 || got.Left[0].Why != replace.Word {
			t.Errorf("%q leaves %+v and replaces %+v", in, got.Left, got.Replaced)
		}
	}
	// A value may have a login in it, which was hidden in the text first.
	url, err := replacer(t, replace.Options{Logins: func(text string) []replace.Match {
		i := strings.Index(text, "=") + 1
		return []replace.Match{{Start: i, End: len(text), Kind: replace.KindLogin}}
	}}).With(replace.Text("path", "disk77?k=<redacted:4>", "delta"))
	if err != nil {
		t.Fatal(err)
	}
	if got := url.Text("xdisk77?k=qwer"); len(got.Left) != 1 || got.Left[0].Start != 1 || got.Left[0].Why != replace.Glued {
		t.Errorf("%q leaves %+v", got.Text, got.Left)
	}
	if got := r.Text("the fan, xjplantedx and the node10.0.0.7"); len(got.Left) != 0 {
		t.Errorf("chance is told of: %+v", got.Left)
	}
}

func TestFind(t *testing.T) {
	r := replacer(t, replace.Options{})
	got := r.Find("a RVB2K9Q7741 on %72vhost07")
	if len(got) != 2 || got[0].Value != 0 || got[0].Start != 2 || got[0].End != 13 || got[1].Kind != "host" ||
		got[1].Start != 17 || got[1].End != 27 {
		t.Errorf("found %+v", got)
	}
	if got := r.Find("nothing"); len(got) != 0 {
		t.Errorf("found %+v in nothing", got)
	}
}

func TestOptions(t *testing.T) {
	r := replacer(t, replace.Options{
		Logins: func(text string) []replace.Match {
			if i := strings.Index(text, "~~"); i >= 0 {
				return []replace.Match{{Start: i, End: i + 2, Kind: "mark", Now: "!"}}
			}
			return nil
		},
		Also: func(text string) []replace.Match {
			if i := strings.Index(text, "2026"); i >= 0 {
				return []replace.Match{{Start: i, End: i + 4, Kind: "year", Now: "2031"}, {Start: 0, End: 1, Kind: "first"}}
			}
			return nil
		},
	})
	got := r.Text("x ~~ in 2026 http://a:b@h")
	if want := "<redacted:1> ! in 2031 http://a:b@h"; got.Text != want || len(got.Replaced) != 3 ||
		got.Replaced[1].Kind != "mark" || got.Replaced[2].Kind != "year" {
		t.Errorf("became %q with %+v", got.Text, got.Replaced)
	}
	if got := r.Under(replace.Options{}).Text("~~ 2026"); got.Text != "~~ 2026" {
		t.Errorf("without the options it became %q", got.Text)
	}
}

// A match of the caller's own for a login may be half of a secret that has an @ in it.
func TestLoginsGrow(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Secret("password", "pa:ss@Word77")}, replace.Options{
		Logins: func(text string) []replace.Match {
			i := strings.Index(text, "pa:ss@")
			return []replace.Match{{Start: i, End: i + 5, Kind: "login"}}
		}})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Text("to pa:ss@Word77 now").Text; got != "to <redacted:12> now" {
		t.Errorf("with a secret it became %q", got)
	}
	if got := r.Text("to pa:ss@host now").Text; got != "to <redacted:5>@host now" {
		t.Errorf("without one it became %q", got)
	}
}

func TestWithin(t *testing.T) {
	loose := replace.Text("serial", "RVB2K9Q7741", "serial-1")
	loose.Within = true
	r, err := replace.New([]replace.Value{loose, replace.Text("host", "rvhost07", "alpha")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	const in, want = "vpd_xRVB2K9Q7741y on xrvhost07", "vpd_xserial-1y on xrvhost07"
	if got := r.Text(in); got.Text != want || len(got.Replaced) != 1 || len(got.Left) != 1 || got.Left[0].Kind != "host" {
		t.Errorf("it became %q with %+v and left %+v", got.Text, got.Replaced, got.Left)
	}
}

// What lies within another value is told with that, and not apart.
func TestToldAsOne(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Text("host", "rvbmc02005ea1b2c3", "alpha"),
		replace.Number("mac", "02005ea1b2c3", "0a11225a3344")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"xrvbmc02005ea1b2c3z": "host", "x02005ea1b2c3z": "mac"} {
		if left, found := r.Text(in).Left, r.Find(in); len(left) != 1 || left[0].Kind != want || len(found) != 1 ||
			found[0].Kind != want {
			t.Errorf("of %q %+v is left and %+v found, want one %s", in, left, found, want)
		}
	}
}

// A machine's name may be its password too, and is told of within a word as a password is.
func TestNameThatIsASecret(t *testing.T) {
	name := replace.Text("host", "rvmonde", "alpha")
	for want, values := range map[int][]replace.Value{0: {name}, 1: {name, replace.Secret("password", "rvmonde")}} {
		r, err := replace.New(values, replace.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Text("xrvmonde").Left; len(got) != want {
			t.Errorf("of %d values %d are told of, want %d", len(values), len(got), want)
		}
	}
}

func TestPlace(t *testing.T) {
	r := replacer(t, replace.Options{})
	twice := in64("a " + in64("b rvhost07 c"))
	got := r.Text("on rvhost07: " + twice + " .")
	if len(got.Replaced) != 2 {
		t.Fatalf("replaced %+v", got.Replaced)
	}
	for i, want := range []string{"alpha", in64("a " + in64("b alpha c"))} {
		for _, by := range []int{0, 5} {
			start, end := got.Replaced[i].Moved(by).Place()
			if text := strings.Repeat("-", by) + got.Text; text[start:end] != want {
				t.Errorf("moved by %d, it stands at %q, want %q", by, text[start:end], want)
			}
		}
	}
}

// A + is a blank only in the query of a URL, which does not go on behind its word.
func TestQueryEnds(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Text("name", "AB+12/7", "z z"), replace.Text("host", "rv host", "a+b")},
		replace.Options{Logins: func(string) []replace.Match { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"why?\nput /x/AB+12%2F7":          "why?\nput /x/z%20z",
		`{"a":"why?","b":"/x/AB+12%2F7"}`: `{"a":"why?","b":"/x/z%20z"}`,
		`"why?\nput /x/AB+12%2F7"`:        `"why?\nput /x/z%20z"`,
		"?a&quot; /x/AB+12%2F7":           "?a&quot; /x/z%20z",
		"/x?a=1&h=AB%2B12%2F7 /AB+12%2F7": "/x?a=1&h=z+z /z%20z",
		"/x?a=1&h=rv+host":                "/x?a=1&h=a%2Bb",
		`"\/x?a=1\u0026h=rv+host"`:        `"\/x?a=1\u0026h=a%2Bb"`,
		"/x?h=rv+host /y?h=rv+host":       "/x?h=a%2Bb /y?h=a%2Bb",
		"/x?a rv+host":                    "/x?a rv+host",
	} {
		if got := r.Text(in).Text; got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

// The time grows as the text does, and not as its square: these took more than a minute.
func TestTimeGrowsAsTheText(t *testing.T) {
	r := replacer(t, replace.Options{})
	for _, line := range []string{"https://rv:P@ss/word@h/a\n", "/x/RVB2%4B9Q7741/y\n", `RVB2\u004b9Q7741 `} {
		t.Run(line[:8], func(t *testing.T) {
			took := func(n int) time.Duration {
				text, best := strings.Repeat(line, n), time.Hour
				for range 3 {
					start := time.Now()
					r.Text(text)
					best = min(best, time.Since(start))
				}
				return best
			}
			few, many := took(1000), took(16000)
			if many > 80*few { // 16 times the text, and 256 times as long if it is the square
				t.Errorf("16 times the text took %.0f times as long", float64(many)/float64(few))
			}
		})
	}
}

// An ordinary word is hidden beside the name of a password in each reading of the text.
func TestOrdinaryInEscapes(t *testing.T) {
	r, err := replace.New([]replace.Value{replace.Secret("password", "admin")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"password%3Dadmin":                       "password%3D<redacted:5>",
		"&quot;password&quot;:&quot;admin&quot;": "&quot;password&quot;:&quot;<redacted:5>&quot;",
		`"{\"password\":\"admin\"}" by admin`:    `"{\"password\":\"<redacted:5>\"}" by admin`,
		"user%3Dadmin":                           "user%3Dadmin",
	} {
		if got := r.Text(in).Text; got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestLearnedInBase64(t *testing.T) {
	login := in64("see http://bob:rv-New.Pass5@h/")
	got := replacer(t, replace.Options{}).Text(login + " and " + login).Learned
	if len(got) != 1 || got[0].Text != "rv-New.Pass5" {
		t.Errorf("learned %d values", len(got))
	}
}

func TestWith(t *testing.T) {
	r := replacer(t, replace.Options{})
	got := r.Text("ftp://bob:rv-New.Pass5@h and RVNEWUNIT77")
	if len(got.Learned) != 1 {
		t.Fatalf("learned %d values", len(got.Learned))
	}
	more, err := r.With(append(got.Learned, replace.Text("serial", "RVNEWUNIT77", "QWNEWUNIT12"))...)
	if err != nil {
		t.Fatal(err)
	}
	const line = "rv-New.Pass5 on RVNEWUNIT77 and RVB2K9Q7741"
	if got := more.Text(line); got.Text != "<redacted:12> on QWNEWUNIT12 and XKD4M1T0093" ||
		got.Replaced[1].Value != len(machine)+1 {
		t.Errorf("became %q with %+v", got.Text, got.Replaced)
	}
	if got := r.Text(line).Text; got != "rv-New.Pass5 on RVNEWUNIT77 and XKD4M1T0093" {
		t.Errorf("the first one changed: %q", got)
	}
	if got := r.Text("http://bob:swordfish@h").Learned; len(got) != 0 {
		t.Errorf("learned what it knew: %d values", len(got))
	}
	// Two that grow from one do not share what they add, also where it has room for more.
	for _, n := range []int{4, 2} {
		var values []replace.Value
		for i := range n {
			values = append(values, replace.Text("x", fmt.Sprintf("RVMORE%d%d", n, i), fmt.Sprintf("QQMORE%d%d", n, i)))
		}
		var err error
		if r, err = r.With(values...); err != nil {
			t.Fatal(err)
		}
	}
	a, err1 := r.With(replace.Text("x", "RVONE111", "QQONE999"))
	b, err2 := r.With(replace.Text("x", "RVTWO222", "QQTWO888"))
	if got := a.Text("RVONE111 RVTWO222").Text + b.Text("RVONE111 RVTWO222").Text; errors.Join(err1, err2) != nil ||
		got != "QQONE999 RVTWO222RVONE111 QQTWO888" {
		t.Errorf("became %q", got)
	}
}

func TestRefused(t *testing.T) {
	ip := netip.MustParseAddr
	for name, c := range map[string]struct {
		values []replace.Value
		want   error
	}{
		"two that become one":  {[]replace.Value{replace.Text("a", "one", "x"), replace.Text("b", "two", "X")}, replace.ErrSame},
		"one given twice":      {[]replace.Value{replace.Text("a", "one", "x"), replace.Text("b", "ONE", "x")}, nil},
		"numbers of two kinds": {[]replace.Value{replace.Number("a", "02005ea1b2c3", "02005efffea1b2c3")}, replace.ErrValue},
		"no number":            {[]replace.Value{replace.Number("a", "02005EA1B2C3", "0a11225a3344")}, replace.ErrValue},
		"addresses of two kinds": {[]replace.Value{replace.Address("a", ip("192.0.2.1"), ip("2001:db8::1"))},
			replace.ErrValue},
		"too many secrets": {[]replace.Value{replace.Secret("a", strings.Repeat("s3", 1<<19)+"x")}, replace.ErrTooMuch},
	} {
		_, err := replace.New(c.values, replace.Options{})
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	r := replacer(t, replace.Options{})
	if _, err := r.With(replace.Text("serial", "RVOTHER", "XKD4M1T0093")); !errors.Is(err, replace.ErrSame) {
		t.Errorf("a later value may become what an earlier one does: %v", err)
	}
}

// Each place that is told is written by its form, both as it was and as it is.
func TestForms(t *testing.T) {
	r := replacer(t, replace.Options{})
	was, now := map[string]string{}, map[string]string{}
	for _, v := range [][3]string{{"serial", "RVB2K9Q7741", "XKD4M1T0093"}, {"host", "rvhost07", "alpha"},
		{"mac", "02005ea1b2c3", "0a11225a3344"},
		{"uuid", "5f1a6c3e9b2d4e7f8a01c2d3e4f5a6b7", "00112233445546778899aabbccddeeff"}} {
		was[v[0]], now[v[0]] = v[1], v[2]
	}
	was["ip"], now["ip"] = "198.51.100.17", "192.0.2.5"
	for _, found := range []string{"RVB2K9Q7741", "rvb2k9q7741", "RVHOST07", "02:00:5E:A1:B2:C3", "0200.5ea1.b2c3",
		"02%3a00%3a5e%3aa1%3ab2%3ac3",
		"02%253A00%253A5E%253AA1%253AB2%253AC3", "0x02005efffea1b2c3", "02005effffa1b2c3",
		"0000-5EFF-FEA1-B2C3", "02:00:5e:03:00:a1:b2:c3",
		"5F1A6C3E-9B2D-4E7F-8A01-C2D3E4F5A6B7", "5f1a6c3e9b2d4e7f8a01c2d3e4f5a6b7", "198.51.100.17", "198.051.100.017",
		"::ffff:198.51.100.17", in64("a rvhost07 b"), in64("a " + in64("b RVB2K9Q7741") + " c"),
		`02\u003a00\u003a5e\u003aa1\u003ab2\u003ac3`,
		"02&#58;00&#58;5e&#58;a1&#58;b2&#58;c3", base64.RawURLEncoding.EncodeToString([]byte("??>>??>> rvhost07"))} {
		got := r.Text("( " + found + " )")
		if len(got.Replaced) != 1 {
			t.Errorf("%q: %d places in %q", found, len(got.Replaced), got.Text)
			continue
		}
		f := got.Replaced[0]
		text := inner(t, got.Text, f.In)
		if stands := text[f.Start:f.End]; f.Form.Write(now[f.Kind]) != stands {
			t.Errorf("%q: %q stands there and the form %+v writes %q", found, stands, f.Form, f.Form.Write(now[f.Kind]))
		}
		// Filled with the first value again, the text is what it was.
		back := text[:f.Start] + f.Form.Write(was[f.Kind]) + text[f.End:]
		for run := f.In; run != nil; run = run.In {
			outer := inner(t, got.Text, run.In)
			back = outer[:run.Start] + run.Write(back) + outer[run.End:]
		}
		if back != "( "+found+" )" {
			t.Errorf("%q was filled again as %q by %+v", found, back, f.Form)
		}
	}
	if got := (replace.Form{Notation: "00:00:00:00:00:00"}).Write("0a11"); got != "" {
		t.Errorf("a number that is too short is written as %q", got)
	}
}

// inner is the text that the run in is of, or text itself.
func inner(t *testing.T, text string, in *replace.Run) string {
	t.Helper()
	if in == nil {
		return text
	}
	packed := inner(t, text, in.In)[in.Start:in.End]
	enc := base64.RawStdEncoding
	if in.URL {
		enc = base64.RawURLEncoding
	}
	b, err := enc.DecodeString(strings.TrimRight(packed, "="))
	if err != nil {
		t.Fatalf("%q is no base64: %v", packed, err)
	}
	return string(b)
}

// Lines of base64 are filled up again as they were.
func TestWrapped(t *testing.T) {
	r := replacer(t, replace.Options{})
	wrap := func(text, sep string) string {
		return strings.Join(slices.Collect(func(yield func(string) bool) {
			for p := in64(text); p != ""; {
				n := min(64, len(p))
				if !yield(p[:n]) {
					return
				}
				p = p[n:]
			}
		}), sep)
	}
	text := strings.Repeat("the log of the unit ", 4) + "RVB2K9Q7741" + strings.Repeat(" says nothing", 3)
	for _, sep := range []string{"\n", "\r\n  "} {
		want := wrap(strings.ReplaceAll(text, "RVB2K9Q7741", "XKD4M1T0093"), sep)
		if got := r.Text("log:\n\n" + wrap(text, sep) + "\n.").Text; got != "log:\n\n"+want+"\n." {
			t.Errorf("with %q it became\n%s", sep, got)
		}
	}
	lines := strings.Split(wrap("\x01\xff"+text, "\n"), "\n")
	got := r.Text(strings.Join(lines, "\n")).Text
	if !strings.HasPrefix(got, lines[0]+"\n<redacted:") || strings.Contains(got, lines[1]) {
		t.Errorf("of bytes on several lines it left\n%s", got)
	}
}

func TestOrdinary(t *testing.T) {
	for _, w := range []string{"admin", "Admin", "ADMINISTRATOR", "root", "x7!", "é1"} {
		if !replace.Ordinary(w) {
			t.Errorf("%q is no ordinary word", w)
		}
	}
	for _, w := range []string{"", "admin1", "swordfish", "0000", "Zq4!", "hunter2", "xkqzjwpv"} {
		if replace.Ordinary(w) {
			t.Errorf("%q is an ordinary word", w)
		}
	}
}

// The bytes of a number or an address go where they are written as numbers, and nothing that only looks like some of them.
func TestBytesOfNumbers(t *testing.T) {
	ip := netip.MustParseAddr
	r, err := replace.New([]replace.Value{replace.Number("mac", "02005e5a7e91", "0a11225a3344"),
		replace.Number("uuid", "6f1d2c3b4a5946879786a5b4c3d2e1f0", "00112233445546778899aabbccddeeff"),
		replace.Address("ip", ip("203.0.113.93"), ip("192.0.2.1")), replace.Address("ip", ip("10.0.0.1"), ip("192.0.2.2")),
		replace.Address("ip", ip("2001:db8::4a59:4687:9786:a5b4"), ip("2001:db8::1"))}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for in, goes := range map[string]string{
		"rsp: 11 02 00 5e 5a 7e 91":                         "11 02 00 5e 5a 7e 91",
		"0x02 0x00 0x5e 0x5a 0x7e 0x91":                     "0x02 0x00 0x5e 0x5a 0x7e 0x91",
		"2 0 94 90 126 145":                                 "2 0 94 90 126 145",
		"rsp: cb 00 71 5d":                                  "cb 00 71 5d",
		"rsp: 00 cb 00 71 5d":                               "00 cb 00 71 5d",
		"at 0xcb00715d":                                     "0xcb00715d",
		"6f 1d 2c 3b 4a 59 46 87 97 86 a5 b4 c3 d2 e1 f0":   "6f 1d 2c 3b 4a 59 46 87 97 86 a5 b4 c3 d2 e1 f0",
		"3b 2c 1d 6f 59 4a 87 46 97 86 a5 b4 c3 d2 e1 f0":   "3b 2c 1d 6f 59 4a 87 46 97 86 a5 b4 c3 d2 e1 f0",
		"f0 e1 d2 c3 b4 a5 86 97 87 46 59 4a 3b 2c 1d 6f":   "f0 e1 d2 c3 b4 a5 86 97 87 46 59 4a 3b 2c 1d 6f",
		"20 01 0d b8 00 00 00 00 4a 59 46 87 97 86 a5 b4 .": "20 01 0d b8 00 00 00 00 4a 59 46 87 97 86 a5 b4",
		"cb 00 71 5d 00 01":                                 "", // four bytes of more
		"10 0 0 1":                                          "", // an address that any four small numbers may be
		"02 00 5e 5a 7e 92":                                 "",
	} {
		want := in
		if goes != "" {
			want = strings.Replace(in, goes, fmt.Sprintf("<redacted:%d>", len(goes)), 1)
		}
		if got := r.Text(in).Text; got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestHolds(t *testing.T) {
	r := replacer(t, replace.Options{})
	mac := hwid.Digits("02005ea1b2c3")
	b, _ := hex.DecodeString(string(mac))
	mixed := []byte{0x3e, 0x6c, 0x1a, 0x5f, 0x2d, 0x9b, 0x7f, 0x4e, 0x8a, 0x01, 0xc2, 0xd3, 0xe4, 0xf5, 0xa6, 0xb7}
	for name, b := range map[string][]byte{"a MAC address": append([]byte{1, 2}, b...), "a UUID as SMBIOS has it": mixed,
		"an address after a code": {0, 198, 51, 100, 17}, "a text": []byte("xx RVB2K9Q7741"),
		"in two bytes each": []byte("r\x00v\x00h\x00o\x00s\x00t\x000\x007\x00")} {
		if !r.Holds(b) {
			t.Errorf("%s is not held", name)
		}
	}
	for name, b := range map[string][]byte{"an address among more": {0, 1, 198, 51, 100, 17},
		"nothing": []byte("the fan is up")} {
		if r.Holds(b) {
			t.Errorf("%s is held", name)
		}
	}
	if got := r.Bytes("2001:0db8:0000:0000:0000:0000:00a1:0007"); len(got) != 0 {
		t.Errorf("an address in full is told of as its bytes: %v", got)
	}
	if got := r.Bytes("20 01 0d b8 00 00 00 00 00 00 00 00 00 a1 00 07"); len(got) != 1 {
		t.Errorf("the bytes of an address are told of at %v", got)
	}
	r, err := replace.New([]replace.Value{replace.Text("name", "\u017e\u00f3\u0142w", "alpha")}, replace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := replace.New([]replace.Value{replace.Text("name", "fan7", "alpha")}, replace.Options{}); err != nil ||
		!r.Holds([]byte("\x01fan7\x02")) {
		t.Errorf("a name of four characters is not held, %v", err)
	}
	if !r.Holds([]byte("\x01\u017e\u00f3\u0142w\x02")) || r.Holds([]byte("\x01\u017e\u00f3w\x02")) {
		t.Error("of a name that is not ASCII it is wrong what is held")
	}
}
