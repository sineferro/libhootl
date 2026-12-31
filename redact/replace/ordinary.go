// SPDX-License-Identifier: BSD-3-Clause

package replace

import (
	"strings"
	"unicode/utf8"
)

// minSought is the fewest characters of a secret that is looked for: shorter ones stand in any text by chance.
const minSought = 4

// Ordinary reports whether a password is one that a text holds as an ordinary word. It is if it has fewer than four characters,
// or is, whatever its case, a word that programs write in their logs and lists all the time, such as admin, operator or default.
//
// Hiding such a word everywhere would damage each line with it, and show what the password is by the lines that lost a word. So
// it is hidden only where something beside it says that it is a password. All else is no ordinary word, also a word of the
// language such as swordfish, and a number such as 0000: a list can only be right about words that it has.
func Ordinary(secret string) bool {
	return secret != "" && utf8.RuneCountInString(secret) < minSought || ordinary[strings.ToLower(secret)]
}

// ordinary are words that name accounts, roles, services and settings, or say what happened.
var ordinary = func() map[string]bool {
	words := map[string]bool{}
	for w := range strings.FieldsSeq(`
		access account active admin administrator administrators admins alert anonymous audit auth auto automatic
		backup boot chassis client closed cluster community config configuration connect connected console control controller
		critical daemon data database debug default demo device disable disabled down
		enable enabled engineer error event factory failed failure false field firmware
		global group guest hardware health host info install internal kernel local localhost login logout
		maintenance manage management manager master memory message monitor monitoring
		network nobody node none normal null oper operator operators owner
		pass passed password power primary private production public read readonly ready redfish remote reset role root running
		secondary secret secure security sensor server service session setup shell started state status stopped storage success
		successful super superuser supervisor support sysadmin system systems
		tech technician temp temporary test tester testing token trap true unknown update upgrade user username users
		vendor version virtual warning write`) {
		words[w] = true
	}
	return words
}()
