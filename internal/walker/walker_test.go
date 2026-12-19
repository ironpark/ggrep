package walker

import (
	"runtime"
	"testing"
)

func TestTrimDisplayRootAndJoin(t *testing.T) {
	if runtime.GOOS == "windows" {
		cases := []struct {
			root string
			name string
			want string
		}{
			{`C:\`, "foo.txt", `C:\foo.txt`},
			{`C:\\`, "foo.txt", `C:\foo.txt`},
			{`C:\proj\`, "foo.txt", `C:\proj\foo.txt`},
			{`C:\proj`, "foo.txt", `C:\proj\foo.txt`},
			{`\\server\share\`, "foo.txt", `\\server\share\foo.txt`},
			{`sub\`, "foo.txt", `sub\foo.txt`},
		}
		for _, tc := range cases {
			gotRoot := trimDisplayRoot(tc.root)
			got := joinDisplay(gotRoot, tc.name, "")
			if got != tc.want {
				t.Errorf("root=%q name=%q: trim=%q join=%q, want %q", tc.root, tc.name, gotRoot, got, tc.want)
			}
		}
		return
	}

	cases := []struct {
		root string
		name string
		want string
	}{
		{"/", "foo.txt", "/foo.txt"},
		{"///", "foo.txt", "/foo.txt"},
		{"/tmp/proj/", "foo.txt", "/tmp/proj/foo.txt"},
		{"sub/", "foo.txt", "sub/foo.txt"},
	}
	for _, tc := range cases {
		gotRoot := trimDisplayRoot(tc.root)
		got := joinDisplay(gotRoot, tc.name, "")
		if got != tc.want {
			t.Errorf("root=%q name=%q: trim=%q join=%q, want %q", tc.root, tc.name, gotRoot, got, tc.want)
		}
	}
}
