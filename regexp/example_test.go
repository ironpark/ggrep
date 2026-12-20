package regexp_test

import (
	"fmt"

	"github.com/ironpark/ggrep/regexp"
)

func ExampleCompile() {
	re, err := regexp.Compile(`func\s+(\w+)\(`)
	if err != nil {
		panic(err)
	}
	fmt.Println(re.MatchString("func SearchFiles(root string)"))
	// Output:
	// true
}

func ExampleRegexp_FindAllString() {
	re := regexp.MustCompile(`[a-z]+[0-9]+`)
	fmt.Println(re.FindAllString("foo1 bar baz23 qux4", -1))
	// Output:
	// [foo1 baz23 qux4]
}

func ExampleRegexp_ReplaceAllString() {
	re := regexp.MustCompile(`(\w+)=(\d+)`)
	fmt.Println(re.ReplaceAllString("a=1 b=2", "$1:$2"))
	// Output:
	// a:1 b:2
}
