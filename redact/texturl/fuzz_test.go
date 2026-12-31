// SPDX-License-Identifier: BSD-3-Clause

package texturl

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzIn holds that the parts lie in the text, in order, and that the work is bounded.
func FuzzIn(f *testing.F) {
	for _, s := range []string{`https://rv:tall-1@h.example:8443/a/b;v=1/c?x=2&y=3#p=5`, `smb://RV/rv:ta?ll-1@h/a`,
		`<a://b:c>@d</`, `smb%3A%2F%2Frv%3Atall-1%40h%2Fa a://b`, `"//rv:tall",-1@h`, `a:\/\/rv:<redacted:4>x@h`,
		`a://b:c d@e //f`, "\\a://\\\"@"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		end := 0
		for p := range In(text) {
			if p.Start < end || p.End <= p.Start || p.End > len(text) {
				t.Fatalf("%q: a part at %d to %d after one that ends at %d", text, p.Start, p.End, end)
			}
			if p.Relative && p.Kind != Value || p.Name != "" && p.Kind != Value {
				t.Fatalf("%q: %+v", text, p)
			}
			end = p.End
		}
		r := reader{t: text, yield: func(Part) bool { return true }}
		if r.all(); r.work > 100*len(text)+1000 {
			t.Fatalf("%q: %d bytes are read of %d", text, r.work, len(text))
		}
	})
}

// aPort is the start of a password that looks like a port, or like what a program writes for one that it does not have.
const aPort = `^(?:[0-9]{1,5}|-1|(?i:null|undefined|none|nil|nan)|(?i:ports?)|\$?\{[^{}\s"'/@]+\}|%[sdu]|\$[A-Z_]+)`

var (
	// account is an account with a domain or none, as people write one.
	account = regexp.MustCompile(`^(?:[A-Za-z](?:[\w\-]*\w)?(?:[\\;/@.][A-Za-z](?:[\w\-]*\w)?)?)?$`)
	// told is a password that the package says it does not tell: each entry is one of the things its comment names.
	told = regexp.MustCompile(strings.Join([]string{
		aPort + `(?:[^\w=@$].*)?\s`,                               // a port, and a blank
		aPort + `[^\w?#=@$].*[?&;#][^&;#]*=`, `@.+[?&;#][^&;#]*=`, // a port or a host, and a name in a query
		aPort + `(?:[^\w=@$].*)?["'](?:["'\s<>:\\;,&|+)}\]]|.*["'<>])`, // a port, and the end of a string
		`(?:` + aPort + `(?:[^\w=@$].*)?|@.*)</`,                       // a port or a host, and a tag
		`^//.*[\s/?#<>"']`, `(?:^|\W)[\w+.\-]*://`,                     // another URL
		`@.*(?:\w|["'<>]).*\s`, `@.+\s.+`, // a host, and a blank
		`@.+["'<>](?:\W|.*["'<>])`, // a host, and the end of a string
	}, "|"))
	// toldDotted is one behind an account with a dot.
	toldDotted = regexp.MustCompile(strings.Join([]string{
		aPort + `(?:[/?]|\W*\\[nrt])`,                                       // a port, and a path or the end of a line
		aPort + `(?:[^\w=@$].*)?(?:<[A-Za-z]|["'][:\\;,&|+)}\]])`,           // a port, and a tag or the end of a string
		`^\W*(?:\s|/.*\s)`, `^\W*(?:/.*)?(?:["'](?:["'<\s]|.*["'<>\s])|</)`, // no port, and the end of the URL
		`^\W*(?:/.*)?//`, `^[,;=(\[<"'][A-Za-z0-9+.\-]*://`, // another URL
	}, "|"))
	// likeHost is what makes a MAC address or one of IPv6.
	likeHost = regexp.MustCompile(`/[0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5}$|(?:^|@)[0-9A-Fa-f]*:[0-9A-Fa-f:.%]*(?:\W|$)`)
)

// escapes are ways to write the signs of a URL, each for one sign and what stands for it.
var escapes = []*strings.Replacer{
	strings.NewReplacer(":", "%3A", "/", "%2F", "@", "%40", `\`, "%5C", "%", "%25", "?", "%3F", "#", "%23"),
	strings.NewReplacer(":", "&#58;", "/", "&#47;", "@", "&#64;", `\`, "&#92;", "&", "&amp;", "?", "&#63;", "#", "&#35;",
		`"`, "&quot;", "<", "&lt;", ">", "&gt;"),
	strings.NewReplacer(":", `\u003a`, "/", `\u002f`, "@", `\u0040`, `\`, `\u005c`, "?", `\u003f`, "#", `\u0023`),
	strings.NewReplacer(":", `\x3a`, "/", `\x2f`, "@", `\x40`, `\`, `\x5c`, "?", `\x3f`, "#", `\x23`),
}

var (
	// wordLike is a password that no sign makes look like something else, so that a login with it is found in every form.
	wordLike = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9!$^*_+.\-]{2,39}$`)
	nameLike = regexp.MustCompile(`^[A-Za-z][\w\-]{0,20}(?:\\[A-Za-z][\w\-]{0,20})?$`)
	hostLike = regexp.MustCompile(`^(?:[a-z][a-z0-9\-]{0,20}(?:\.[a-z]{2,8})?|10\.2\.3\.[0-9])$`)
)

// FuzzForms plants a login in the forms that no URL has, and holds the same as FuzzLogin.
func FuzzForms(f *testing.F) {
	for form := range uint8(16) {
		f.Add("rv", "tall-1", "h", form, uint8(2))
		f.Add(`RV\rv`, "Tall!1", "10.2.3.4", form, uint8(3))
	}
	f.Fuzz(func(t *testing.T, name, password, host string, form, at uint8) {
		if !wordLike.MatchString(password) || !hostLike.MatchString(host) || !nameLike.MatchString(name) ||
			portWord.MatchString(password) || strings.Contains(name, `\u`) { // DOMAIN\u00e4 is a sign by its code
			return
		}
		escape := escapes[form%4].Replace
		cut := 1 + int(at)%(len(password)-1)
		before, broken, after := "", "", "@"+host+"/a"
		switch form % 16 {
		case 0, 1, 2, 3:
			before, after = escape("smb://"+name+":"), escape(after)
		case 4, 5, 6, 7:
			before, after = "get "+escape("smb://"+name+":"), " failed"
		case 8:
			before = "curl -k " + name + ":"
		case 9:
			before, after = "http_proxy="+name+":", "@"+host
		case 10:
			before, after = "curl "+name+":", "@[2001:db8::1]:3128"
		case 11:
			before = "GET /fetch/https:/" + name + ":"
		case 12:
			before, after = "get https:///"+name+":", ""
		case 13:
			before, after = `get https:\\`+name+":", ""
		case 14:
			before, broken = "smb://"+name+":", "\n"
		case 15:
			before, broken, after = "smb://"+name+":", "\\\r\n  ", " failed"
		}
		if broken != "" && portWord.MatchString(password[:cut]) ||
			form%16 == 8 && addressed.MatchString(name+":") || form%16 == 9 && labelled.MatchString(name+":") {
			return
		}
		text := before + password[:cut] + broken + password[cut:] + after
		left := []byte(text)
		for p := range In(text) {
			if p.Kind != Host && p.Kind != Segment {
				clear(left[p.Start:p.End])
			}
		}
		if left = left[len(before) : len(text)-len(after)]; strings.ContainsAny(string(left), alphanumeric) {
			t.Fatalf("%q: %q of the password is left, with the parts %s", text, left, read(text))
		}
	})
}

// FuzzLogin plants a login in a text and holds that each letter and digit of its password is in a part that a caller hides.
func FuzzLogin(f *testing.F) {
	for _, password := range []string{"tall-1", "#tall-1", "/tall-1", "?tall-1", "ta@#l", "ta@l/l", "ta l", "t<l", ">tall",
		`ta"l`, `ta",l`, "4471/tall", "ta//l:@", "ta'l", `ta\l`, " tall", "tall ", "t/a://b", "447100", "ta,/l",
		"4471#ll", "ta/ll=x", "@''ll", `ta"l"l`, "4471?a=ll", "ta@l:l"} {
		for i, name := range []string{"rv", `RV\rv`, "rv@rvhost", "RV/rv", "RV;rv", "rv.lab", ""} {
			f.Add(name, password, uint8(i))
		}
	}
	f.Fuzz(func(t *testing.T, name, password string, form uint8) {
		if password == "" || len(password) > 40 || len(name) > 20 || !account.MatchString(name) || !utf8.ValidString(password) ||
			told.MatchString(password) ||
			strings.Contains(name, ".") && toldDotted.MatchString(password) || likeHost.MatchString(name+":"+password) ||
			strings.ContainsFunc(password, func(c rune) bool { return c < ' ' || c == 0x7f }) {
			return
		}
		before, after := "mounted ", " at last"
		switch form % 4 {
		case 1:
			before, after = `mount "`, `" failed`
		case 2:
			before, after = "from=https://10.2.3.4/b,", ";https://10.2.3.4/c"
		case 3:
			before, after = `{"Image":"`, `","Inserted":true}`
			for _, s := range []*string{&name, &password} {
				data, err := json.Marshal(*s, jsontext.EscapeForHTML(false))
				if err != nil {
					t.Fatal(err)
				}
				*s = string(data[1 : len(data)-1])
			}
		}
		before += "smb://" + name + ":"
		text := before + password + "@h.example/a" + after
		left := []byte(password)
		for p := range In(text) {
			for i := max(p.Start, len(before)); i < min(p.End, len(before)+len(password)); i++ {
				if p.Kind != Host && p.Kind != Segment {
					left[i-len(before)] = ' '
				}
			}
		}
		if strings.ContainsAny(string(left), alphanumeric) {
			t.Fatalf("%q: %q of the password is left, with the parts %s", text, left, read(text))
		}
	})
}
