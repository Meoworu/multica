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

func TestDirectTechDocument(t *testing.T) {
	const doc = "https://example.feishu.cn/docx/test"
	v, err := directInput("FD-7 "+doc, `{"development":{"pmo":"FD-7","tech_doc_url":"`+doc+`"}}`)
	if err != nil || v.TechDocURL != doc {
		t.Fatalf("lost explicit input: %+v %v", v, err)
	}
	if v, err = directInput("FD-7 "+doc, ""); err != nil || v.TechDocURL != "" {
		t.Fatal("free text inferred as a document")
	}
	for _, note := range []string{
		`{"development":{"pmo":"FD-7","tech_doc_url":"https://feishu.cn.evil.example/docx/id"}}`,
		`{"development":{"pmo":"FD-7","tech_doc_url":"https://user@feishu.cn/x"}}`,
		`{"development":{"pmo":"FD-7","tech_doc_url":"https://feishu.cn/x?access_token=secret"}}`,
		`{"development":{"pmo":"FD-7","tech_doc_url":"http://feishu.cn/x"}}`,
		`{"development":{"pmo":"FD-7","tech_doc_url":"https://feishu.cn/x","tech_doc_url":"https://feishu.cn/y"}}`,
		`{"development":{"pmo":"FD-7","tech_doc_url":"https://feishu.cn/x"}} {"development":{"pmo":"FD-7","tech_doc_url":"https://feishu.cn/y"}}`,
	} {
		if _, err = directInput("FD-7", note); err == nil {
			t.Fatal("unexpected acceptance", note)
		}
	}
}

func TestDelegatedSourceIsExplicit(t *testing.T) {
	const note = `{"development":{"pmo":"FD-7","tech_doc_url":"https://example.feishu.cn/docx/x"}}`
	v, found, err := delegatedInput("assign to materials\n" + note)
	if err != nil || !found || v.PMO != "FD-7" || v.TechDocURL == "" {
		t.Fatal(found, err)
	}
	for _, text := range []string{"Discuss " + note, "> " + note, "no input", "example\n```json\n" + note + "\n```"} {
		if _, found, _ := delegatedInput(text); found {
			t.Fatal("prose created a binding", text)
		}
	}
	for _, text := range []string{note + "\n" + note, `{"development":{"pmo":"FD-7","invalid":"field"}}`, `{"development":{"pmo":"FD-7","pmo":"FD-7"}}`} {
		if _, found, err := delegatedInput(text); !found || err == nil {
			t.Fatal("ambiguous input accepted")
		}
	}
}
