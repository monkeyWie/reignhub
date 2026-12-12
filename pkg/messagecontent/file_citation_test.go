package messagecontent

import "testing"

func TestFileCitationText(t *testing.T) {
	const cite = `:codex-file-citation{path="/Application Support/inputs/abc/域名 汇总.csv" artifact_kind="workbook" purpose="source"}`
	const name = "`域名 汇总.csv`"
	for _, tc := range []struct{ source, want string }{
		{"分析完成。\n\n" + cite, "分析完成。\n\n" + name},
		{"分析完成。\r\n" + cite + "\r\n:" + cite, "分析完成。\r\n" + name + "\r\n" + name},
		{`:codex-file-citation{purpose="source" path="D:\project\docs\report.csv"}`, "`report.csv`"},
		{":codex-file-citation{path=\"/tmp/part`a`.csv\"}", "`` part`a`.csv ``"},
		{"~~~text\n" + cite + "\n~~~", "~~~text\n" + cite + "\n~~~"},
		{"`example\n" + cite + "\nends`", "`example\n" + cite + "\nends`"},
		{"> " + cite, "> " + cite},
		{"Example: " + cite, "Example: " + cite},
		{cite + " extra", cite + " extra"},
	} {
		if got := FileCitationText(tc.source, false); got != tc.want {
			t.Errorf("format %q: got %q, want %q", tc.source, got, tc.want)
		}
	}
	const partial = "Answer\n\n:codex-file-citation{path=\"/demo"
	if FileCitationText(partial, true) != "Answer\n\n" || FileCitationText(partial, false) != partial {
		t.Fatal("incomplete citation did not follow the streaming state")
	}
}
