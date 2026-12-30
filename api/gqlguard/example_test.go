// SPDX-License-Identifier: BSD-3-Clause

package gqlguard_test

import (
	"context"
	"fmt"

	"github.com/sineferro/libhootl/api/gqlguard"
)

type library struct{}

type book struct{ title string }

func (*library) Books(ctx context.Context) []*book {
	b := gqlguard.About[*gqlguard.Budget](ctx)
	if !b.Visit(2) {
		return nil
	}
	return []*book{{b.Text("Emma")}, {b.Text("Ulysses")}}
}

func (b *book) Title() string { return b.title }

func Example() {
	s := gqlguard.New(`type Query { books: [Book!]! } type Book { title: String! }`, &library{}, 100)
	about := func(b *gqlguard.Budget) any { return b }
	fmt.Println(result(s.Ask(context.Background(), about, `{ books { title } }`, "", nil)))
	fmt.Println(result(s.Ask(context.Background(), about, `{ a: books { title } b: books { title } }`, "", nil)))
	// Output:
	// {"books":[{"title":"Emma"},{"title":"Ulysses"}]}
	// refused: gqlguard: the question asks for too much
}

func result(answer []byte, err error) string {
	if err != nil {
		return "refused: " + err.Error()
	}
	return string(answer)
}
