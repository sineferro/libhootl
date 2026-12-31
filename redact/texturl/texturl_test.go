// SPDX-License-Identifier: BSD-3-Clause

package texturl

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"
)

var kinds = map[Kind]string{Host: "host", User: "user", Password: "password", Value: "value", Segment: "segment",
	Unclear: "unclear"}

// read is the parts of text, each as its kind and its text, but those of the kinds in without.
func read(text string, without ...Kind) string {
	var out []string
	for p := range In(text) {
		if !slices.Contains(without, p.Kind) {
			out = append(out, kinds[p.Kind]+"="+text[p.Start:p.End])
		}
	}
	return strings.Join(out, " | ")
}

func reads(t *testing.T, cases [][3]string, without ...Kind) {
	t.Helper()
	for _, c := range cases {
		t.Run(c[0], func(t *testing.T) {
			if got := read(c[1], without...); got != c[2] {
				t.Errorf("%s\nhas  %s\nwant %s", c[1], got, c[2])
			}
		})
	}
}

func TestParts(t *testing.T) {
	reads(t, [][3]string{
		{"all of a URL", `https://rv:tall-1@h.example:8443/a/b;v=1/c?x=2&y=3;z=4#p=5`,
			`user=rv | password=tall-1 | host=h.example | segment=a | segment=b | value=1 | ` +
				`segment=c | value=2 | value=3 | value=4 | value=5`},
		{"an address of IPv6", `http://[2001:db8::7]:80/`, `host=[2001:db8::7]`},
		{"an account alone", `ssh://rv@h.example`, `user=rv | host=h.example`},
		{"no account", `redis://:tall-1@h/0`, `password=tall-1 | host=h | segment=0`},
		{"an empty login", `ftp://:@h/a`, `host=h | segment=a`},
		{"a query of one value", `/a?tall-1`, `segment=a | value=tall-1`},
		{"a fragment that is a pointer", `/a#/b/c`, `segment=a`},
		{"a share", `mount //h.example/a`, `host=h.example | segment=a`},
		{"an export", `h.example:/a/b`, `host=h.example | segment=a | segment=b`},
		{"an export of a name with no dot", `a:/b`, ``},
		{"no URL", `1 // 2, 3/4 and 1://x`, ``},
		{"a scheme that ends in a digit", `s3://b/c`, `host=b | segment=c`},
		{"a URL in a query, which goes on after it", `/a?u=https://h.example/b&t=1`,
			`segment=a | host=h.example | segment=b | value=1`},
		{"a path in a query", `/a?u=/b&t=1`, `segment=a | value=/b | value=1`},
		{"base64 with slashes", "-----BEGIN X-----\n//rvhost/a\n-----END X-----\n//h/a", `host=h | segment=a`},
		{"base64 in one line", "-----BEGIN X----- //rvhost/aAbBcCdDeEfF= -----END X-----", ``},
	})
}

func TestNamesOfValues(t *testing.T) {
	type value struct {
		name, text string
		relative   bool
	}
	for text, want := range map[string][]value{
		`/a?x%20y=1&t=a+b%2Fc`: {{"x%20y", "1", true}, {"t", "a b/c", true}},
		`/a;p=1#q=2`:           {{"p", "1", false}, {"q", "2", false}},
		`https://h/a?x=1`:      {{"x", "1", false}},
		`/a?only`:              {{"", "only", true}},
		`/a?bad=50%+1`:         {{"bad", "50% 1", true}},
		`/a?u=//h/b&t=1`:       {{"t", "1", true}},
	} {
		var got []value
		for p := range In(text) {
			if p.Kind == Value {
				got = append(got, value{p.Name, p.Value(text), p.Relative})
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

// A plus sign is a blank in a query alone, and an escape is undone everywhere.
func TestValueOfPassword(t *testing.T) {
	const text = `smb://RV%5Crv:ta%40l+1@h/my%20files`
	var got []string
	for p := range In(text) {
		got = append(got, p.Value(text))
	}
	if want := []string{`RV\rv`, `ta@l+1`, `h`, `my files`}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestStops(t *testing.T) {
	n := 0
	for range In(`a://b:c@d/e smb%3A%2F%2Frv%3Atall-1%40h`) {
		n++
		break
	}
	if n != 1 {
		t.Errorf("%d parts after a break", n)
	}
}

// Each login is plain, though a sign in it ends a URL elsewhere.
func TestLogins(t *testing.T) {
	reads(t, [][3]string{
		{"a domain", `smb://RV\rv:tall-1@h/a`, `user=RV\rv | password=tall-1 | host=h`},
		{"a domain, as JSON writes it", `{"a":"smb://RV\\rv:tall-1@h/a","b":"x@y"}`, `user=RV\\rv | password=tall-1 | host=h`},
		{"a domain, in JSON in JSON", `{\"a\":\"smb://RV\\\\rv:tall-1@h\"}`, `user=RV\\\\rv | password=tall-1 | host=h`},
		{"a domain and no password", `smb://RV\rv@h/a`, `user=RV\rv | host=h`},
		{"a domain, and an account like a line's end", `smb://RV\nick:tall-1@h/a`, `user=RV\nick | password=tall-1 | host=h`},
		{"a domain and a semicolon", `smb://RV;rv:tall-1@h/a`, `user=RV;rv | password=tall-1 | host=h`},
		{"an account like an address", `smb://rv@rv.example:ta#ll-1@h/a`, `user=rv@rv.example | password=ta#ll-1 | host=h`},
		{"a quote in the account", `https://o'rv:tall-1@h/a`, `user=o'rv | password=tall-1 | host=h`},
		{"an @", `https://rv:ta@ll-1@h/a`, `user=rv | password=ta@ll-1 | host=h`},
		{"an @ and a hash", `https://rv:ta@#ll-1@h/a`, `user=rv | password=ta@#ll-1 | host=h`},
		{"a slash", `smb://rv:ta/ll-1@h/a`, `user=rv | password=ta/ll-1 | host=h`},
		{"a slash first", `smb://rv:/tall-1@h/a`, `user=rv | password=/tall-1 | host=h`},
		{"a slash after an equals sign", `smb://rv:ta=/ll-1@h/a`, `user=rv | password=ta=/ll-1 | host=h`},
		{"a question mark", `smb://rv:ta?ll-1@h/a`, `user=rv | password=ta?ll-1 | host=h`},
		{"a hash first", `smb://RV\rv:#tall-1@h/a`, `user=RV\rv | password=#tall-1 | host=h`},
		{"a quote", `https://rv:ta"ll-1@h/a`, `user=rv | password=ta"ll-1 | host=h`},
		{"a quote that is escaped", `{"a":"https://rv:ta\"ll-1@h/a"}`, `user=rv | password=ta\"ll-1 | host=h`},
		{"an apostrophe in quotes", `mount "smb://rv:ta'll-1@h/a" failed`, `user=rv | password=ta'll-1 | host=h`},
		{"a backslash", `https://rv:ta\ll-1@h/a`, `user=rv | password=ta\ll-1 | host=h`},
		{"an angle bracket", `https://rv:ta<ll-1@h/a`, `user=rv | password=ta<ll-1 | host=h`},
		{"two slashes", `https://rv:ta://ll-1@h/a`, `user=rv | password=ta://ll-1 | host=h`},
		{"more digits than a port has", `https://rv:447100/tall-1@h/a`, `user=rv | password=447100/tall-1 | host=h`},
		{"a part that is redacted", `https://rv:<redacted:4>ll-1@h/a`, `user=rv | password=<redacted:4>ll-1 | host=h`},
		{"no scheme", `//rv:ta\ll-1@h/a`, `user=rv | password=ta\ll-1 | host=h`},
		{"slashes that JSON escapes", `{"a":"smb:\/\/rv:tall-1@h\/a"}`, `user=rv | password=tall-1 | host=h`},
		{"a scheme with a digit", `ALL_PROXY=socks5://rv:tall-1@h:1080`, `user=rv | password=tall-1 | host=h`},
		{"three slashes", `https:///rv:tall-1@h/a`, `user=rv | password=tall-1 | host=h`},
		{"backslashes", `https:\\rv:tall-1@h\a`, `user=rv | password=tall-1 | host=h`},
		{"slashes by their numbers", `https:\u002f\u002Frv:tall-1@h/a`, `user=rv | password=tall-1 | host=h`},
		{"slashes as HTML escapes them", `https:&#x2F;&#47;rv:tall-1@h/a`, `user=rv | password=tall-1 | host=h`},
		{"a number too large for a port", `https://rv.lab:98765/tall-1@h/a`, `user=rv.lab | password=98765/tall-1 | host=h`},
		{"a host of IPv6 without brackets", `https://rv:tall-1@2001:db8::1/a`, `user=rv | password=tall-1 | host=2001:db8::1`},
		{"in a query", `/a?u=smb://RV\rv:ta/ll-1@h/a&x=y`, `user=RV\rv | password=ta/ll-1 | host=h | value=y`},
		{"after another URL", `https://10.2.3.4,//RV\rv:tall-1@h/a`, `host=10.2.3.4 | user=RV\rv | password=tall-1 | host=h`},
		{"behind one that is redacted", `https://<redacted:2>:<redacted:6>@h.example/a?x=1`, `host=h.example | value=1`},
	}, Segment)
}

func TestLoginsInLogs(t *testing.T) {
	inner, err := json.Marshal(map[string]string{"Image": `smb://RV\rv:ta"ll-1@h/a`})
	if err != nil {
		t.Fatal(err)
	}
	outer, err := json.Marshal(map[string]string{"MESSAGE": "sent " + string(inner)})
	if err != nil {
		t.Fatal(err)
	}
	const login = `user=rv | password=tall-1 | host=h.example`
	reads(t, [][3]string{
		{"syslog", `<14>Dec 30 10:11:12 bmc mountd[412]: mount smb://rv:tall-1@h.example/a.iso: refused`, login},
		{"the journal", `Dec 30 10:11:12 bmc bmcweb[90]: (uri="https://rv:tall-1@h.example/a") from root@10.2.3.4`, login},
		{"curl", `curl -k -X GET 'https://rv:tall-1@h.example:8443/redfish/v1/' -H 'Accept: a/b'`, login},
		{"mount", `mount -t cifs -o ro,vers=3 //rv:tall-1@h.example/a /mnt/b`, login},
		{"ipmitool", `ipmitool -H 10.2.3.4 raw 0x32 0x9f smb://rv:tall-1@h.example/a.iso`, login},
		{"round brackets", `failed (https://rv:tall-1@h.example).`, login},
		{"square brackets", `[https://rv:tall-1@h.example] failed`, login},
		{"angle brackets", `<https://rv:tall-1@h.example>; rel="next"; x="a@b"`, login},
		{"a comma", `https://rv:tall-1@h.example, then a@b`, login},
		{"a full stop", `see https://rv:tall-1@h.example.`, login},
		{"two in a line", `a://rv:tall-1@h.example -> b://rv:tall-1@h.example`, login + ` | ` + login},
		{"two in a word", `a://rv:tall-1@h.example,b://rv:tall-1@h.example`, login + ` | ` + login},
		{"line ends as text", `a\nhttps://rv:tall-1@h.example\r\nb`, login},
		{"a line's end in the password", `smb://rv:ta\nll-1@h.example/a`, `user=rv | password=ta\nll-1 | host=h.example`},
		{"JSON in JSON", string(outer), `user=RV\\\\rv | password=ta\\\"ll-1 | host=h`},
		{"cut off in the password", `mount smb://rv:tal`, `unclear=rv:tal`},
		{"cut off behind a sign", `mount smb://RV\rv:ta/l`, `unclear=RV\rv:ta/l`},
		{"cut off, and a line after it", "mount smb://rv:tal\r\n\r\nnext", `unclear=rv:tal`},
		{"cut off in JSON", `{"MESSAGE":"mount smb://rv:tal"}`, `unclear=rv:tal`},
		{"cut off, and words after it", `mount smb://rv:tall-1 failed`, `unclear=rv:tall-1`},
		{"cut off, and a comma", `mount smb://rv:tall-1, retry`, `unclear=rv:tall-1,`},
		{"cut off, and a colon", `mount smb://rv.example:tall-1: no such host`, `unclear=rv.example:tall-1:`},
		{"cut off behind an @", `mount smb://rv:ta@l:l-1 failed`, `unclear=rv:ta@l:l-1`},
		{"cut off in the host", `mount smb://rv:tall-1@h.exa`, `user=rv | password=tall-1 | host=h.exa`},
	}, Segment)
}

// Each text may hold a login, and may as well not. What may be of it starts where a login does and ends at the last @.
func TestUnclear(t *testing.T) {
	reads(t, [][3]string{
		{"the domain before a slash", `smb://RV/rv:tall-1@h/a`, `unclear=RV/rv:tall-1 | host=h | segment=a`},
		{"the same and a question mark", `smb://RV/rv:ta?ll-1@h/a`, `unclear=RV/rv:ta?ll-1 | host=h | segment=a`},
		{"an @, a hash and a name", `smb://rv:ta@ll#x=1@h/a`, `unclear=rv:ta@ll#x=1 | host=h | segment=a`},
		{"digits, a hash and a name", `smb://rv:4471#tall=1@h/a`, `unclear=rv:4471#tall=1 | host=h | segment=a`},
		{"a dot, and the same", `smb://rv.lab:4471#tall=1@h/a`, `unclear=rv.lab:4471#tall=1 | host=h | segment=a`},
		{"zeros", `mount smb://rv:000000 1@h/a`, `unclear=rv:000000 1 | host=h | segment=a`},
		{"a dot, digits and signs", `smb://rv.lab:2024!/tall@h/a`, `unclear=rv.lab:2024!/tall | host=h | segment=a`},
		{"a blank and an ampersand", `smb://rv:tall -1&x@h/a`, `unclear=rv:tall -1&x | host=h | segment=a`},
		{"a blank and an address", `smb://rv:tall -1@[2001:db8::1]/a`, `unclear=rv:tall -1 | host=[2001:db8::1] | segment=a`},
		{"the same and a blank", `smb://RV/rv:tall -1@h/a`, `unclear=RV/rv:tall -1 | host=h | segment=a`},
		{"a domain with a dot", `smb://rv.example\rv:tall-1@h`, `unclear=rv.example\rv:tall-1 | host=h`},
		{"a domain that is an address", `smb://10.2.3.4\rv:tall-1@h`, `unclear=10.2.3.4\rv:tall-1 | host=h`},
		{"digits and a slash", `smb://rv:4471/tall-1@h/a`, `unclear=rv:4471/tall-1 | host=h | segment=a`},
		{"digits and a question mark", `smb://rv:4471?tall-1@h/a`, `unclear=rv:4471?tall-1 | host=h | segment=a`},
		{"digits and a name of a query", `smb://rv:4471?ta=ll-1@h/a`, `unclear=rv:4471?ta=ll-1 | host=h | segment=a`},
		{"digits and a quote", `smb://rv:4471"tall-1@h/a`, `unclear=rv:4471"tall-1 | host=h | segment=a`},
		{"digits and a parameter", `smb://rv:4471/a;x=1;tall@h/a`, `unclear=rv:4471/a;x=1;tall | host=h | segment=a`},
		{"digits and a hash, behind a name with a dot", `smb://rv.lab:4471#tall-1@h/a`,
			`unclear=rv.lab:4471#tall-1 | host=h | segment=a`},
		{"digits and a bracket, behind the same", `smb://rv.lab:4471<tall-1@h/a`,
			`unclear=rv.lab:4471<tall-1 | host=h | segment=a`},
		{"digits and a quote, behind the same", `smb://rv.lab:4471"tall-1@h/a`,
			`unclear=rv.lab:4471"tall-1 | host=h | segment=a`},
		{"an @ and a slash", `smb://rv:ta@ll/-1@h/a`, `unclear=rv:ta@ll/-1 | host=h | segment=a`},
		{"a login, and an @ in the path", `https://rv:tall-1@h.example/b/a@b`, `unclear=rv:tall-1@h.example/b/a | host=b`},
		{"the same, redacted", `https://<redacted:2>:<redacted:6>@h.example/b/a@b`,
			`unclear=<redacted:2>:<redacted:6>@h.example/b/a | host=b`},
		{"a port, and an @ in the path", `https://bmc:8443/@a/b.js`, `unclear=bmc:8443/ | host=a | segment=b.js`},
		{"an @ and a blank", `smb://rv:ta@l l-1@h/a`, `unclear=rv:ta@l l-1 | host=h | segment=a`},
		{"an @ and a blank right behind it", `smb://rv:ta@ ll-1@h/a`, `unclear=rv:ta@ ll-1 | host=h | segment=a`},
		{"an @, a quote and a comma", `smb://rv:ta@l",-1@h/a`, `unclear=rv:ta@l",-1 | host=h | segment=a`},
		{"an @ and two quotes", `smb://rv:ta@''ll-1@h/a`, `unclear=rv:ta@''ll-1 | host=h | segment=a`},
		{"a quote first, behind an account like an address", `smb://rv@rv.example:'+tall-1@h/a`,
			`unclear=rv@rv.example:'+tall-1 | host=h | segment=a`},
		{"a quote and a comma", `smb://rv:tall",-1@h/a`, `unclear=rv:tall",-1 | host=h | segment=a`},
		{"a blank", `smb://rv:tall -1@h/a`, `unclear=rv:tall -1 | host=h | segment=a`},
		{"a blank, and no scheme", `mount //rv:tall -1@h/a /b`, `unclear=rv:tall -1 | host=h | segment=a | segment=b`},
		{"a blank first", `smb://rv: tall-1@h.example:/a`, `unclear=rv: tall-1 | host=h.example | segment=a`},
		{"digits, and a quote and a sign", `smb://rv:4471/ta"&ll@h`, `unclear=rv:4471/ta"&ll | host=h`},
		{"another URL", `smb://rv:t/a://ll-1@h/a`, `unclear=rv:t/a://ll-1 | host=h | segment=a`},
		{"no scheme and a port", `http_proxy=rv:tall-1@h:3128`, `unclear=rv:tall-1 | host=h`},
		{"no scheme, a domain and an export", `scp "RV\rv:ta@ll-1@h:/a"`, `unclear=RV\rv:ta@ll-1 | host=h | segment=a`},
		{"escaped as a whole", `smb%3A%2F%2Frv%3Atall-1%40h%2Fa`, `unclear=rv%3Atall-1 | host=h`},
		{"escaped twice", `/p/smb%253A%252F%252Frv%253Atall-1%2540h/a`, `segment=p | unclear=rv%253Atall-1 | host=h | segment=a`},
		{"only the scheme's signs escaped", `smb%3a%2f%2frv:tall-1@h/a`, `unclear=rv:tall-1 | host=h`},
		{"a token, escaped as a whole", `s3%3A%2F%2Ftall1%40h%2Fa`, `unclear=tall1 | host=h`},
	})
}

// The scheme, its slashes or its signs are not as a URL has them, and the login is one all the same.
func TestLoginsOfOtherForms(t *testing.T) {
	reads(t, [][3]string{
		{"no scheme and a path", `curl -k rv:tall-1@h/a`, `unclear=rv:tall-1 | host=h`},
		{"no scheme, an address and a path", `rv:tall-1@10.2.3.4/a`, `unclear=rv:tall-1 | host=10.2.3.4`},
		{"no scheme and nothing behind", `http_proxy=rv:tall-1@h`, `unclear=rv:tall-1@h`},
		{"no scheme, and a full stop", `to rv:tall-1@h.example.`, `unclear=rv:tall-1@h.example`},
		{"no scheme and an address", `to rv:tall-1@10.2.3.4, x`, `unclear=rv:tall-1 | host=10.2.3.4`},
		{"no scheme and no host", `(rv:t@ll!1)`, `unclear=rv:t@ll!1`},
		{"no scheme and a home", `scp rv:tall-1@h:~/a`, `unclear=rv:tall-1 | host=h`},
		{"no scheme and a file", `scp rv:tall-1@h:a.iso`, `unclear=rv:tall-1 | host=h`},
		{"no scheme, IPv6 and a port", `http_proxy=rv:tall-1@[2001:db8::1]:3128`, `unclear=rv:tall-1 | host=[2001:db8::1]`},
		{"no scheme and IPv6", `curl rv:tall-1@[2001:db8::1]`, `unclear=rv:tall-1 | host=[2001:db8::1]`},
		{"no scheme, and an @ in the path", `curl rv:tall-1@h/a/b@c`, `unclear=rv:tall-1@h/a/b | host=c`},
		{"no scheme and a mail address", `curl rv@rv.example:tall-1@h/a`, `unclear=rv@rv.example:tall-1 | host=h`},
		{"no scheme and a domain", `curl RV\rv:tall-1@h/a`, `unclear=RV\rv:tall-1 | host=h`},
		{"no scheme and a domain that is escaped", `curl RV%5Crv:tall-1@h/a`, `unclear=RV%5Crv:tall-1 | host=h`},
		{"one slash", `GET /fetch/https:/rv:tall-1@h/a`, `user=rv | password=tall-1 | host=h`},
		{"one slash and a token", `https:/rvtall1@h/a`, `user=rvtall1 | host=h`},
		{"one slash and an unknown scheme", `rtmp:/rv:tall-1@h/a`, `user=rv | password=tall-1 | host=h`},
		{"one slash, cut off", `get https:/rv:tall-1`, `unclear=rv:tall-1`},
		{"three slashes, cut off", `get https:///rv:tall-1`, `unclear=rv:tall-1`},
		{"backslashes, cut off", `get https:\\rv:tall-1 failed`, `unclear=rv:tall-1`},
		{"escaped by HTML, cut off", `get https:&#x2F;&#x2F;rv:tall-1`, `unclear=rv:tall-1`},
		{"escaped as a whole, cut off", `get smb%3A%2F%2Frv%3Atall-1 failed`, `unclear=rv%3Atall-1`},
		{"the same in a path", `/p/smb%3A%2F%2Frv%3Atall-1`, `unclear=rv%3Atall-1`},
		{"the login escaped alone", `smb://rv%3Atall-1%40h/a`, `unclear=rv%3Atall-1 | host=h`},
		{"the login escaped alone, cut off", `smb://rv%3Atall-1`, `unclear=rv%3Atall-1`},
		{"all signs by HTML", `smb&#58;&#47;&#47;rv&#58;tall-1&#64;h/a`, `unclear=rv&#58;tall-1 | host=h`},
		{"all signs by HTML, by name", `smb&colon;&sol;&sol;rv&colon;tall-1&commat;h/a`, `unclear=rv&colon;tall-1 | host=h`},
		{"all signs by HTML, twice", `smb&amp;#58;&amp;#47;&amp;#47;rv&amp;#58;tall-1&amp;#64;h/a`,
			`unclear=rv&amp;#58;tall-1 | host=h`},
		{"all signs by their numbers", `smb\u003a\u002f\u002frv\u003atall-1\u0040h/a`, `unclear=rv\u003atall-1 | host=h`},
		{"slashes as C escapes them", `smb:\x2f\x2frv:tall-1@h/a`, `user=rv | password=tall-1 | host=h`},
		{"all signs as C escapes them", `smb\x3a\x2f\x2frv\x3atall-1\x40h/a`, `unclear=rv\x3atall-1 | host=h`},
		{"slashes by name", `smb:&sol;&sol;rv:tall-1@h/a`, `user=rv | password=tall-1 | host=h`},
		{"backslashes escaped", `smb:%5C%5Crv:tall-1@h/a`, `unclear=rv:tall-1 | host=h`},
		{"behind a certificate that was cut off", "-----BEGIN CERTIFICATE-----\nMIIa/b+c\n mount //rv:tall-1@h/a",
			`user=rv | password=tall-1 | host=h`},
	}, Segment)
}

// The end of a line in a login does not end it.
func TestLoginsOverTwoLines(t *testing.T) {
	reads(t, [][3]string{
		{"in the password", "mount smb://rv:tal\nl-1@h/a", "unclear=rv:tal\nl-1 | host=h"},
		{"in the password, indented", "mount smb://rv:tal\r\n  l-1@h/a", "unclear=rv:tal\r\n  l-1 | host=h"},
		{"behind a backslash", "mount smb://rv:tal\\\nl-1@h/a", "unclear=rv:tal\\\nl-1 | host=h"},
		{"twice cut off", "mount smb://rv:tal\nl-1 failed", "unclear=rv:tal\nl-1"},
		{"behind the colon", "smb://rv:\ntall-1@h/a", "unclear=rv:\ntall-1 | host=h"},
		{"behind the colon of a name with a dot", "smb://rv.lab:\ntall-1@h/a", "unclear=rv.lab:\ntall-1 | host=h"},
		{"behind the user", "smb://rv\n:tall-1@h/a", "unclear=rv\n:tall-1 | host=h"},
		{"behind the slashes", "smb://\nrv:tall-1@h/a", "unclear=\nrv:tall-1 | host=h"},
		{"behind an @", "smb://rv:ta@l\nl-1@h/a", "unclear=rv:ta@l\nl-1 | host=h"},
	}, Segment)
}

// What a caller knows to be no login is read as if there were none.
func TestSettled(t *testing.T) {
	for _, c := range [][3]string{
		{`https://bmc:8443/a/b@v2.iso?x=1`, `bmc:8443/a/b`, `host=bmc | segment=a | segment=b@v2.iso | value=1`},
		{`https://rv:tall-1@h.example/b/a@b`, `rv:tall-1@h.example/b/a`,
			`user=rv | password=tall-1 | host=h.example | segment=b | segment=a@b`},
		{`https://bmc:8443/a?x@y`, `bmc:8443/a?x`, `host=bmc | segment=a | value=x@y`},
		{`see tcp://bmc:ssh, smb://rv:4471/x@h`, `bmc:ssh,`, `host=bmc | unclear=rv:4471/x | host=h`},
		{`see root:adm@h:22`, `root:adm`, `host=h`},
		{`see root:adm@h, a`, `root:adm@h`, ``},
		{`smb%3A%2F%2Frv%3Atall-1%40h`, `rv%3Atall-1`, ``},
	} {
		var out []string
		for p := range Settled(c[0], func(text string) bool { return text == c[1] }) {
			out = append(out, kinds[p.Kind]+"="+c[0][p.Start:p.End])
		}
		if got := strings.Join(out, " | "); got != c[2] {
			t.Errorf("%s\nhas  %s\nwant %s", c[0], got, c[2])
		}
	}
}

// Each text has a colon or an @ behind the start of a URL, and no login.
func TestNoLogin(t *testing.T) {
	for name, text := range map[string]string{
		"a port":                       `https://10.2.3.4:8443/a@b`,
		"a port of a name":             `https://h.example:8443/a@b`,
		"a port and no path":           `see https://bmc:8443, a@b`,
		"a port before a query":        `https://h.example:8443?a@b`,
		"an address of IPv6":           `https://[2001:db8::7]:8443/a@b`,
		"a MAC address in a path":      `https://h.example/00:11:22:33:44:55@eth0`,
		"a file's name":                `https://h.example/logo@2x.png`,
		"a query behind a port":        `https://bmc:8443/a?x=1&mail=x@y`,
		"a query of a login":           `https://<redacted:2>:<redacted:6>@h.example/a?mail=x@y`,
		"a colon and a mail address":   `see https://h.example: x@y`,
		"a time in a path":             `https://bmc/a/12:30/b@c`,
		"an address and a path":        `https://10.2.3.4/a:b@c`,
		"an image's digest":            `docker://reg.example/fw:1.2@sha256:00aa11bb`,
		"an annotation":                `https://bmc/a:Members@odata.count`,
		"JSON":                         `{"a":"https://h.example:8443","b":"x@y"}`,
		"JSON with an empty port":      `{"a":"https://h.example:","b":"x@y"}`,
		"JSON in JSON":                 `{\"a\":\"https://h.example\",\"b\":\"x@y\"}`,
		"JSON with slashes escaped":    `{"a":"https:\/\/h.example\/a?x=1","b":"x@y"}`,
		"HTML":                         `<b>https://bmc:8443</b>:x@y`,
		"a tag after a port":           `https://h.example:8443<br>x@y`,
		"a link":                       `<https://h.example:8443>;to=x/a@b`,
		"a line's end as text":         `https://h.example/a\nto:x@y`,
		"what a help text writes":      `smb://<user>:<password>@<host>/a, or https://host:port`,
		"a login that is redacted":     `mount smb://<redacted:2>:<redacted:6>@h.example/a for x@y`,
		"a URL escaped as a whole":     `https%3A%2F%2Fh.example%2Fa%40b`,
		"numbers that look like a URL": `pci://0000:3b:00.0`,
		"IPv6 without brackets":        `https://2001:db8::7 to x@y`,
		"a name after a colon":         `//foo:bar`,
		"two words":                    `https://bmc/a :b@c`,
		"a port of one digit":          `https://bmc:9/x`,
		"the highest port":             `https://bmc:65535/x`,
		"an account and an @":          `https://<redacted:2>@h.example/a@b`,
		"a port that is filled in":     `http://localhost:${port}`,
		"a host and a port filled in":  `http://{host}:{port}/a@b, https://$HOST:$PORT and http://%s:%d/`,
		"a port and a backtick":        "`http://localhost:3030`",
		"two servers":                  `tcp://eth1:0;h:5555 kafka://rv1:9092,rv2:9092/a`,
		"a comment":                    `//TODO:fix @param x`,
		"a mail address":               `mailto:rv@h.example and to: rv@h.example:/a`,
		"a copy":                       `rsync rv@h.example:/a 10:11:12 rv@h:22`,
		"a redaction and a port":       `http_proxy=<redacted:10>@h:3128`,
		"a time and an @":              `at 10:30@noon, 10:30@noon/x or 3:1@h/x`,
		"a MAC address and an @":       `00:11:22:33:44:55@eth0 aa:bb:cc:dd:ee:ff@eth0/x aa:bb:cc:dd:ee:ff@h:/a`,
		"IPv6 and an @":                `fe80::1@eth0/a`,
		"a device and an @":            `0000:3b:00.0@h/a`,
		"a package":                    `@scope/pkg@1.2 npm:pkg@1.2.3 pkg:x@2.0.0-rc.1`,
		"git":                          `git clone git@h:rv/a.git and git@h.example:a/b@c`,
		"another copy":                 `scp file h:/x`,
		"a mail address with a scheme": `mailto:rv@h xmpp:rv@h/res from:rv@h.example`,
		"a sentence":                   `Admin login successful: rv@h.example`,
		"an image and its digest":      `reg:tag@sha256:00aa11bb`,
		"a symbol":                     `std::cout@GLIBCXX_3.4`,
		"a node of a device tree":      `uart0:serial@1f000000`,
		"a port that is a mistake":     `https://bmc:null/redfish https://bmc:-1/x http://bmc:undefined/x`,
		"a picture behind a port":      `https://bmc:8443/assets/icon@2x.png?v=1 https://bmc:8443/js/app@1.2.3.min.js`,
		"an account of Redfish":        `https://bmc:8443/redfish/v1/AccountService/Accounts/rv@corp.example`,
		"a platform's name":            `CPE_NAME="cpe:/o:rv:rvos:32"`,
		"a filter":                     `drawbox=x=10:y=10:color=pink@0.5:t=fill`,
		"a file's URL":                 `file:/a/b:c`,
		"an export and a colon":        `h.example:/a:b@c`,
		"an escaped port":              `https%3A%2F%2Fh.example%3A8443%2Fa%3Ab https%3A%2F%2Fbmc%3A8443`,
		"an escaped query":             `https%3A%2F%2Fh.example%3Fx%3Aa`,
		"a URL and a line after it":    "see https://h.example\nx@y, https://bmc:8443\nx@y",
		"a login and a line after it":  "at https://<redacted:2>:<redacted:6>@h\nx y@z",
	} {
		if got := read(text, Host, Segment, Value); got != "" {
			t.Errorf("%s: %s has %s", name, text, got)
		}
	}
}

// What stands between slashes is a segment, whoever wrote the path.
func TestSegments(t *testing.T) {
	reads(t, [][3]string{
		{"a home", `cp a /home/rvuser/x.iso.`, `segment=home | segment=rvuser | segment=x.iso`},
		{"an export", `rv.example:/exports/RVHOST/`, `segment=exports | segment=RVHOST`},
		{"a token", `(https://h/api/RvTok3n/x)`, `segment=api | segment=RvTok3n | segment=x`},
		{"a member", `"/redfish/v1/Chassis/RVSN0042"`, `segment=redfish | segment=v1 | segment=Chassis | segment=RVSN0042`},
		{"before a query", `/a//b?c=/d/e`, `segment=a | segment=b`},
	}, Host, Value)
}

// A word of many URLs is not read to its end for each: the work grows in step with the text.
func TestWorkGrowsWithText(t *testing.T) {
	const short, long = 4 << 10, 32 << 10
	work := func(text string) int {
		r := reader{t: text, yield: func(Part) bool { return true }}
		r.all()
		return r.work
	}
	for _, unit := range []string{"a://", "a://b:c", "a://b:", "a://b:c@", "a://b/c:d", "a://b:c<", `"a://b:c`, `"//a:b",`,
		`'a://b:c"`, ",//a:b<", ",//a:b", "<//a:b", ",//a/b:c", ",//a:b@c/d", ",//a:b@c</", ",//a:b@c?d=", "//a:b ", "//a/b:c ",
		"@", `@b"`, "a&b=", `a://b:"c@`, "a://<user>:", `\`, `a:\/\/b:c`, "a://b:c/x,//", "a://1:2;c=", "-----BEGIN a ",
		"%3A%2F%2Fa%3A", "a://b\\c", "a:b,", "a:\\\\b:", "a:///b:", "x%3A%2F%2Fa%3A", "%40", "2540"} {
		for _, start := range []string{"", "a://b:", "/a?b=https://c:"} {
			for _, end := range []string{"", "x@y", `",x@y`, " x@y"} {
				text := func(n int) string { return start + strings.Repeat(unit, n/len(unit)) + end }
				few, many := work(text(short)), work(text(long))
				if many > 2*few*long/short || many > 60*long {
					t.Errorf("%q, then many %q, then %q: %d bytes are read of %d, and %d of %d", start, unit, end, few, short,
						many, long)
				}
			}
		}
	}
}

// What is read of a long text is not kept.
func TestMemoryIsBounded(t *testing.T) {
	const n = 256 << 10
	for _, text := range []string{
		"a://b:1/" + strings.Repeat("x/", n/2) + "@h",
		"x%3A%2F%2Fa%3A" + strings.Repeat("%40", n/3),
	} {
		got := testing.AllocsPerRun(1, func() {
			for range In(text) {
			}
		})
		if got > 100 {
			t.Errorf("%.20s: %.0f allocations", text, got)
		}
	}
}
