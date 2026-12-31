// SPDX-License-Identifier: BSD-3-Clause

package textpair_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/redact/credential"
	"github.com/sineferro/libhootl/redact/textpair"
)

var words = []string{"pass", "pw", "secret", "community", "token", "key"}

func secretName(name string) bool { return credential.Named(credential.Field, name) }

func any(textpair.Pair) bool { return true }

// shown is t with the value of each pair in guillemets, with a tilde where nothing says that it ends there.
func shown(t string, ps []textpair.Pair) string {
	var b strings.Builder
	last := 0
	for _, p := range ps {
		loose := ""
		if p.Loose {
			loose = "~"
		}
		fmt.Fprintf(&b, "%s{{%s%s}}", t[last:p.Start], t[p.Start:p.End], loose)
		last = p.End
	}
	return b.String() + t[last:]
}

func TestIn(t *testing.T) {
	for text, want := range map[string]string{
		"nothing here":                                      "nothing here",
		"mount -o user=x,pass=tall //h/s":                   "mount -o user=x,pass={{tall //h/s~}}",
		"user=a,password=b,mode=c":                          "user=a,password={{b~}},mode=c",
		`login --password "tall fence" now`:                 `login --password "{{tall fence}}" now`,
		"run --password=tall --user x":                      "run --password={{tall}} --user x",
		"run --password ta&ll now":                          "run --password {{ta&ll}} now",
		"Password is: tall":                                 "Password is: {{tall~}}",
		"password (new): tall":                              "password (new): {{tall~}}",
		"token=abc.def, then":                               "token={{abc.def}}, then",
		"token: Bearer abc":                                 "token: Bearer {{abc}}",
		"password=tall fence\nfan 3 went":                   "password={{tall fence~}}\nfan 3 went",
		"password=tall token=abc77 went":                    "password={{tall~}} token={{abc77}} went",
		`{"Password": "tall", "Mode": "on"}`:                `{"Password": "{{tall}}", "Mode": "on"}`,
		`{\"Password\":\"ta\\\"ll\",\"a\":1}`:               `{\"Password\":\"{{ta\\\"ll}}\",\"a\":1}`,
		`body {"Password":"tall`:                            `body {"Password":"{{tall~}}`,
		"password=[tall] ok":                                "password=[{{tall}}] ok",
		"Password[tallfence7] set":                          "Password[{{tallfence7}}] set",
		"passwd[12345]: started":                            "passwd[12345]: started",
		"<Password>tall</Password>":                         "<Password>{{tall}}</Password>",
		"log: <Password>tall":                               "log: <Password>{{tall}}",
		`<Param name="password" value="tall"/>`:             `<Param name="password" value="{{tall}}"/>`,
		`<Attribute Name="Admin Password">tall</Attribute>`: `<Attribute Name="Admin Password">{{tall}}</Attribute>`,
		"password=<redacted:4> went":                        "password=<redacted:4> went",
		"Sense Key: Medium Error":                           "Sense Key: Medium Error",
	} {
		got := textpair.In(text, words, secretName, any)
		if s := shown(text, got); s != want {
			t.Errorf("%q: %q, want %q", text, s, want)
		}
		for _, p := range got {
			if p.Value != text[p.Start:p.End] {
				t.Errorf("%q: the value %q stands at %q", text, p.Value, text[p.Start:p.End])
			}
		}
	}
}

func TestInAsks(t *testing.T) {
	const text = "pass: tall fence, token=abc"
	var asked []string
	got := textpair.In(text, words, secretName, func(p textpair.Pair) bool {
		asked = append(asked, fmt.Sprint(p.Name, " ", p.First, " ", p.Colon, " ", p.Last))
		return p.Name == "token"
	})
	if want := []string{"pass tall true false", "token abc false true"}; !slices.Equal(asked, want) {
		t.Errorf("asked of %q, want %q", asked, want)
	}
	if len(got) != 1 || got[0].Name != "token" {
		t.Errorf("%+v, want the one that was taken", got)
	}
}

func TestCommands(t *testing.T) {
	for text, want := range map[string]string{
		"ipmitool -H h -p 623 -U rv -P tall chassis": "ipmitool -H h -p 623 -U rv -P {{tall}} chassis",
		"curl -k -u rv:tall https://h/":              "curl -k -u rv:{{tall}} https://h/",
		"curl --proxy-user=rv:tall https://h/":       "curl --proxy-user=rv:{{tall}} https://h/",
		"smbclient -U LAB\\rv%tall //h/a -m SMB3":    "smbclient -U LAB\\rv%{{tall}} //h/a -m SMB3",
		"sshpass -p 'tall fence' ssh h":              "sshpass -p '{{tall fence}}' ssh h",
		"ipmitool -I lanplus -P <password>":          "ipmitool -I lanplus -P <password>",
		"mkdir -P tall":                              "mkdir -P tall",
	} {
		if s := shown(text, textpair.Commands(text)); s != want {
			t.Errorf("%q: %q, want %q", text, s, want)
		}
	}
}

func TestCandidates(t *testing.T) {
	const most = 256
	long := "tall" + strings.Repeat(" fence", 1+most/6)
	for v, want := range map[string][]string{
		"tall":           {"tall"},
		"tall, then":     {"tall,", "tall", "tall, then"},
		"tall;fence. on": {"tall;fence.", "tall;fence", "tall", "tall;fence. on"},
		`"tall" on`:      {"tall", `"tall" on`},
		long:             {"tall"},
	} {
		if got := slices.Compact(textpair.Candidates(v, true)); !slices.Equal(got, want) {
			t.Errorf("%q may be %q, want %q", v, got, want)
		}
	}
	if got := textpair.Candidates("tall, then", false); !slices.Equal(got, []string{"tall, then"}) {
		t.Errorf("a value whose end is known may be %q", got)
	}
}

func TestChosen(t *testing.T) {
	for name, want := range map[string]bool{"AdminPassword": true, "community": true, "Token": false, "ApiKey": false} {
		if textpair.Chosen(name) != want {
			t.Errorf("%s: %v, want %v", name, !want, want)
		}
	}
}

func TestHasFold(t *testing.T) {
	for text, want := range map[string]bool{"the PassWord": true, "KEY": true, "pas s": false, "": false, "to": false} {
		if textpair.HasFold(text, words...) != want {
			t.Errorf("%q: %v, want %v", text, !want, want)
		}
	}
}

// The time grows with the length of a line, whatever names, quotes and brackets it opens over and over: at the square of these
// lengths each would take many minutes.
func TestInLongLines(t *testing.T) {
	for _, unit := range []string{"a=", "passlength=", "password=,", `password="none `, `password="`, "password=[none ",
		"token=(", "password: the "} {
		t.Run(unit, func(t *testing.T) {
			t.Parallel()
			textpair.In("x y\n"+strings.Repeat(unit, (1<<20)/len(unit)), words, secretName, any)
		})
	}
}

func FuzzIn(f *testing.F) {
	for _, s := range []string{"user=x,pass=tall", "--password 'a b' c", "password: tall, x", "<Password>tall</Password>",
		`"pw": "a\"b"`, "token=token=x", "key=<redacted:4>x", `pw:pw:" 0"`, "keY=<keY==0000", "curl -u a:b",
		"smbclient -U a //h/50%b", "pass(a1b2c3d4)"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		for _, ps := range [][]textpair.Pair{textpair.In(text, words, secretName, any), textpair.Commands(text)} {
			for _, p := range ps {
				if p.Start < 0 || p.End <= p.Start || p.End > len(text) || text[p.Start:p.End] != p.Value {
					t.Fatalf("%+v of %q", p, text)
				}
			}
		}
	})
}
