package highlight_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func ExampleHighlighter_Tokenize() {
	ctx := context.Background()
	res, err := highlight.Tokenize(ctx, `const answer = 42`, highlight.Options{
		Language: "go",
	})
	if err != nil {
		panic(err)
	}
	for _, tok := range res.Tokens {
		if tok.Kind == highlight.TokenWhitespace {
			continue
		}
		fmt.Printf("%s:%q [%d:%d]\n", tok.Kind, tok.Value, tok.StartByte, tok.EndByte)
	}
	// Output:
	// keyword.declaration:"const" [0:5]
	// identifier:"answer" [6:12]
	// operator:"=" [13:14]
	// number:"42" [15:17]
}

func ExampleHighlighter_Highlight() {
	ctx := context.Background()
	htmlOut, err := highlight.Highlight(ctx, "SELECT id FROM users;", highlight.Options{
		Language:        "sql",
		WithLineNumbers: true,
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(strings.Contains(string(htmlOut), `<span class="rg-hl-kw">SELECT</span>`))
	// Output:
	// true
}
