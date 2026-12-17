package service

import "testing"

func TestDirectInput(t *testing.T) {
	for _, c := range []struct{ title, note, want string }{
		{"FD-7", "", "FD-7"}, {"FD-7 分支：feature/ui", "", "feature/ui"}, {"FD-7", `{"development":{"pmo":"FD-7","branch":"fix/x"}}`, "fix/x"},
		{"FD-7 FD-8", "", ""}, {"FD-7 分支:main", "", ""}, {"FD-7 分支:master", "", ""}, {"FD-7 分支:fix/a", `{"development":{"pmo":"FD-7","branch":"other"}}`, ""},
	} {
		v, e := directInput(c.title, c.note)
		if (e != nil) != (c.want == "") || v.Branch != c.want {
			t.Fatal(c, v, e)
		}
	}
}
