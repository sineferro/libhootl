// SPDX-License-Identifier: BSD-3-Clause

package textform

import (
	"slices"
	"strings"
	"testing"
)

// marked takes a number that starts with 5a5a5a5a for one that a program invented, and the addresses kept for examples.
func marked(k Kind, value string) bool {
	switch k {
	case GUID, UUID, HexRun:
		return strings.HasPrefix(value, "5a5a5a5a")
	case IPv4:
		return strings.HasPrefix(value, "192.0.2.")
	case Email:
		return strings.HasSuffix(value, "@rv.invalid")
	}
	return false
}

func textsOf(text string, found []Found) []string {
	var out []string
	for _, f := range found {
		out = append(out, text[f.Start:f.End])
	}
	return out
}

// Credentials that say what they are by their form alone are reported whole wherever they stand; what only starts or ends
// as one is not.
func TestCredentialShapes(t *testing.T) {
	const (
		h22 = "rvPlantedHash./0123456"
		h43 = h22 + "rvPlantedHash./012345"
		h86 = h43 + h43
		hdr = "eyJhbGciOiJIUzI1NiJ9"
		pay = "eyJzdWIiOiJydiJ9"
		sig = "rv-Planted_Signature0123456789abcdefghijklm"
	)
	for _, c := range []struct {
		text string
		kind Kind
	}{
		{"$1$rvsalt$" + h22, CryptHash}, {"$5$rvsalt$" + h43, CryptHash}, {"$6$rvsalt$" + h86, CryptHash},
		{"$6$rounds=5000$rvsalt$" + h86, CryptHash}, {"$6$$" + h86, CryptHash}, {"$2$10$" + h43, CryptHash},
		{"$2a$10$" + h43, CryptHash}, {"$2b$12$" + h43, CryptHash}, {"$2x$12$" + h43, CryptHash},
		{"$2y$12$" + h43, CryptHash},
		{"$y$j9T$rvsalt$" + h43, CryptHash}, {"$gy$j9T$rvsalt$" + h43, CryptHash}, {"$7$CU..../....rvsalt$" + h43, CryptHash},
		{`$5$rvsalt$rvPlantedHash.\/0123456rvPlantedHash.\/012345`, CryptHash},
		{hdr + "." + pay + "." + sig, JWT}, {hdr + ".cnYgcGxhbnRlZA." + sig, JWT},
	} {
		for _, around := range [][2]string{{"", ""}, {"root:", ":19000:0:99999:7:::"}, {`{"h":"`, `"}`}, {"Bearer ", " ok"}} {
			want := Found{len(around[0]), len(around[0]) + len(c.text), c.kind}
			for _, path := range []bool{false, true} {
				if got := In(around[0]+c.text+around[1], Options{Path: path}); !slices.Contains(got, want) {
					t.Errorf("%q in %q: %+v", c.text, around, got)
				}
			}
		}
	}
	for _, v := range []string{"$6$", "$1$ and $2$ are the arguments", "$6$rvsalt$****", "$6$rvsalt$<redacted:86>", "$" + h43,
		"$3$rvsalt$" + h43, "$2c$12$" + h43, "$6x$rvsalt$" + h43, "$6$" + h43, "$6$" + strings.Repeat("s", 80) + "$" + h22,
		"$6$rv salt$" + h22, "$1$rvsalt$" + h22[:21], hdr, hdr + "." + pay, hdr + "." + pay + ".", hdr + "..", "eyJ.eyJ.x",
		hdr + "." + pay + ".<redacted:43>", "a.b.c", "bios.setup.example", "RV-1.02.03-rvplantedversionstring",
		"d2a84f4b8b650937ec8f73cd8be2c74add5a911ba64df27458ed8229da804a26",
		"sha256:d2a84f4b8b650937ec8f73cd8be2c74add5a911ba64df27458ed8229da804a26",
		"47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="} {
		for _, f := range In(v, Options{}) {
			if f.Kind == CryptHash || f.Kind == JWT {
				t.Errorf("%q: is one of kind %d", v, f.Kind)
			}
		}
	}
}

// An identifier is found with a word joined to it, and what only resembles one is not.
func TestGluedIdentifiers(t *testing.T) {
	const uuid, mac, wwn = "3f2a9c1e-7b4d-4e6f-9a10-2b3c4d5e6f70", "0e:11:22:33:44:55", "5000c500a1b2c3d4"
	dashed, mixed := strings.ReplaceAll(mac, ":", "-"), strings.Repeat("aB3xY7zQ", 5)
	for _, c := range []struct {
		text, found string
		kind        Kind
	}{
		{"urn:uuid:" + uuid, uuid, UUID}, {"GPU-" + uuid, uuid, UUID}, {uuid + "-0", uuid, UUID},
		{"nqn.2014-08.org.nvmexpress:uuid:" + uuid, uuid, UUID},
		{"NIC1-" + mac, mac, MAC}, {mac + "-eth0", mac, MAC}, {"vlan10-" + mac, mac, MAC},
		{"eth0-" + dashed, dashed, MAC}, {dashed + "-eth0", dashed, MAC},
		{"up enx0e1122334455 now", "0e1122334455", MAC},
		{"naa." + wwn, "naa." + wwn, GUID}, {"id eui." + wwn, "eui." + wwn, GUID},
		{"wwn-0x" + wwn + "-part1", "wwn-0x" + wwn, GUID},
		{"port 506b:4b03:00a1:b2c5 up", "506b:4b03:00a1:b2c5", GUID},
		{"GUID:506b:4b03:00a1:b2c5", "506b:4b03:00a1:b2c5", GUID},
		{"port[1]:506b:4b03:00a1:b2c5: up", "506b:4b03:00a1:b2c5", GUID},
		{"506b:4b03:00a1:b2c5:Port1", "506b:4b03:00a1:b2c5", GUID},
		{"1000:5e03:0000:2002", "1000:5e03:0000:2002", GUID}, {"1000:5eff:fe00:2002", "1000:5eff:fe00:2002", GUID},
		{"on node10.77.3.11 now", "node10.77.3.11", HostAddress}, {"n10.77.3.11", "n10.77.3.11", HostAddress},
		{"lab-bmc-node10.77.3.11", "lab-bmc-node10.77.3.11", HostAddress},
		{"naa." + "5a5a5a5a01234567", "", 0}, {"5a:5a:5a:5a:01:23:45:67:89", "", 0},
		{"0123-" + dashed, "", 0}, {dashed + "-0123", "", 0}, {"x" + uuid, "", 0}, {mac + "0", "", 0},
		{"fenx0e1122334455", "", 0}, {"naa.5000c500a1b2c3d4e", "", 0}, {"10de:2330:10de:16c1", "", 0},
		{"1000:5e04:0000:2002", "", 0}, {"GUID:10de:2330:10de:16c1", "", 0},
		{"506b:4b03:00a1:b2c5:1", "", 0}, {"1:506b:4b03:00a1:b2c5", "", 0}, {":506b:4b03:00a1:b2c5", "", 0},
		{"506b:4b03:00a1:b2c5::", "506b:4b03:00a1:b2c5::", IPv6},
		{"::506b:4b03:00a1:b2c5", "::506b:4b03:00a1:b2c5", IPv6},
		{"at fd00::1 now", "fd00::1", IPv6}, {"at 10:20 now", "", 0},
		{"key " + mixed, mixed, Base64}, {"key " + mixed[1:], "", 0},
		{"fw10.77.3.11", "", 0}, {"v10.77.3.11", "", 0}, {"BMC10.77.3.11", "", 0},
		{"part5.17.3.11", "", 0},
	} {
		var want []Found
		if c.found != "" {
			at := strings.Index(c.text, c.found)
			want = []Found{{at, at + len(c.found), c.kind}}
		}
		if got := In(c.text, Options{Invented: marked}); !slices.Equal(got, want) {
			t.Errorf("%q: %+v, want %+v", c.text, got, want)
		}
	}
}

// What a caller invented is left, in every notation, and what is one digit off is not.
func TestInvented(t *testing.T) {
	const run = "5a5a5a5a0123456789abcdef0123456789abcdef"
	line := "5A5A-5A5A 5A:5A:5A:5A:01:23:45:67 5a5a5a5a-1b2c-4d3e-8f40-0123456789ab " + run + "+Zz9 192.0.2.7 ::ffff:192.0.2.7 " +
		"RV@rv.invalid"
	if got := In(line, Options{Invented: marked}); len(got) != 0 {
		t.Errorf("found %q", textsOf(line, got))
	}
	if got := In(line, Options{}); len(got) != 8 {
		t.Errorf("of all found %q", textsOf(line, got))
	}
	other := strings.NewReplacer("5A:01", "5B:01", "5a5a5a5a-", "5a5a5a5b-", "192.0.2", "192.0.3", "rv.invalid",
		"rv.example").Replace(line)
	want := []string{"5A:5A:5A:5B:01:23:45:67",
		"5a5a5a5b-1b2c-4d3e-8f40-0123456789ab", "192.0.3.7", "::ffff:192.0.3.7",
		"192.0.3.7", "RV@rv.example"}
	if got := textsOf(other, In(other, Options{Invented: marked})); !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}

// A placeholder names no device, in any notation. A digit other than 0 and f may be in a real number.
func TestPlaceholders(t *testing.T) {
	for _, v := range []string{"00:00:00:00:00:00", "FF-FF-FF-FF-FF-FF", "0000.0000.0000", "MAC: 000000000000",
		"mac=ffffffffffff",
		"enx000000000000", "00000000-0000-0000-0000-000000000000", "naa.0000000000000000", "ffff:ffff:ffff:ffff"} {
		for _, f := range In(v, Options{}) {
			if f.Kind == MAC || f.Kind == GUID || f.Kind == UUID {
				t.Errorf("%q: %+v", v, f)
			}
		}
	}
	for _, v := range []string{"11:11:11:11:11:11", "aa-aa-aa-aa-aa-aa", "00:00:00:00:00:01"} {
		if got := In(v, Options{}); !slices.Equal(got, []Found{{0, len(v), MAC}}) {
			t.Errorf("%q: %+v, want an address", v, got)
		}
	}
}

// Logs and paths: what has a form of its own is found in them. A name, a serial number and a short token have none, so nothing is
// told of them, and a caller needs their values, or the names beside them, to know them.
func TestLogsAndPaths(t *testing.T) {
	const token = "Zk93bTlQeDdRMmFzRGZHaEprTDEyMzQ1Njc4OTBxd2Vy"
	for _, c := range []struct {
		text  string
		found []string
	}{
		{"open /home/rvuser/.ssh/known_hosts: denied", nil},
		{"open /home/ops@rv.example/notes", []string{"ops@rv.example"}},
		{"mount rvstore:/exports/rvhost07/boot.iso", nil},
		{"mount 10.77.3.11:/exports/node10.77.3.12/boot.iso", []string{"10.77.3.11", "node10.77.3.12"}},
		{"nfs: /exports/0e1122334455/pxe", []string{"0e1122334455"}},
		{"GET /api/v2/session/" + token + "/status 200", []string{"/api/v2/session/" + token + "/status"}},
		{"GET /redfish/v1/SessionService/Sessions/" + token, []string{token}},
		{"GET /api/v2/session/k7Qx2mP9 200", nil},
		{"GET /redfish/v1/Chassis/RVB2K9Q7741/Power 200", nil},
		{"/redfish/v1/Fabrics/Rv/Endpoints/3f2a9c1e-7b4d-4e6f-9a10-2b3c4d5e6f70", []string{
			"3f2a9c1e-7b4d-4e6f-9a10-2b3c4d5e6f70"}},
		{"Dec 08 13:00:52 rvhost07 sshd[812]: Accepted password for rvuser from 10.77.3.11 port 51022", []string{"10.77.3.11"}},
		{"Admin login successful", nil},
		{"token=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJydiJ9.rv-Planted_Signature01;", []string{
			"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJydiJ9.rv-Planted_Signature01"}},
	} {
		if got := textsOf(c.text, In(c.text, Options{Root: "/redfish/v1/"})); !slices.Equal(got, c.found) {
			t.Errorf("%q: found %q, want %q", c.text, got, c.found)
		}
	}
}

// All of what is found lies within the text, in order and once, and what stands apart is found whatever stands before it.
func FuzzIn(f *testing.F) {
	for _, v := range []string{"", "0E:11:22:33:44:55", "198.18.7.9", "::ffff:10.1.2.3",
		"ops@residue-mail.example", strings.Repeat("zQ7", 14),
		"/redfish/v1/" + strings.Repeat("zQ7", 7) + "/" + strings.Repeat("zQ7", 7), "00:11:22:33:44:55:66:77:88:",
		"a_b/3F2A9C1D_8B7E_4D2A_9C1B_0A1B2C3D4E5F", "5a5a5a5a0123456789abcdef0123456789abcdef+Zz9", "node010.001.02.003",
		"00:00:00:00:00:000",
		"$6$rounds=5000$rvsalt$" + strings.Repeat("rvPlanted0", 9),
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJydiJ9." + strings.Repeat("rv-P", 9)} {
		f.Add(v, false)
		f.Add(v, true)
	}
	f.Fuzz(func(t *testing.T, v string, path bool) {
		if len(v) > 4096 {
			return
		}
		const last = "10.77.3.11"
		text := v + " " + last
		got := In(text, Options{Invented: marked, Path: path, Root: "/redfish/v1/"})
		if !slices.Contains(got, Found{len(v) + 1, len(text), IPv4}) {
			t.Fatalf("%q: %+v, without the address at the end", text, got)
		}
		seen := map[Found]bool{}
		for i, x := range got {
			if x.Start < 0 || x.End <= x.Start || x.End > len(text) || x.Kind == 0 || seen[x] || i > 0 &&
				got[i-1].Start > x.Start {
				t.Fatalf("%q: %+v", text, got)
			}
			seen[x] = true
		}
	})
}
