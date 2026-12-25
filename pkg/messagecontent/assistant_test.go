package messagecontent

import (
	"strings"
	"testing"
)

func TestAssistantDirectives(t *testing.T) {
	const marker = `::browser-complete{title="Checked Safari settings"}`
	for i := 1; i <= len(marker); i++ {
		if !BrowserCompletion(marker[:i], true) {
			t.Fatalf("showed streaming prefix %d", i)
		}
	}
	for _, literal := range []string{"示例 " + marker, "> " + marker, "`" + marker + "`", "    " + marker, "~~~\n" + marker + "\n~~~", marker + " trailing", "A\n" + marker + "\nB", marker[:18]} {
		if BrowserCompletion(literal, false) {
			t.Fatalf("lost commentary %q", literal)
		}
	}
	const review = `::code-comment{title="检查输入" body="保留 \"原值\"" file="/private/path/main.go" start=13 end=15 priority=1}`
	const inbox = `::inbox-item{title="下载就绪" summary="文件可用" id="private"}`
	for _, tc := range []struct{ input, want string }{
		{"说明\n\n" + inbox, "说明\n\n**下载就绪**  \n文件可用"},
		{review, "**检查输入**  \n`main.go:13`  \n保留 \"原值\""},
		{`:codex-annotation{index="2" id="private"}`, "`#2`"},
		{`::other-notice{title="提示" data="private"}`, "**提示**"},
		{"<proposed_plan>\r\n## 计划\r\n</proposed_plan>", "## 计划"},
		{"::codex-realtime-inline{}\n正文", "正文"},
		{"~~~\n" + inbox + "\n~~~", "~~~\n" + inbox + "\n~~~"},
		{"\x60" + inbox + "\x60", "\x60" + inbox + "\x60"},
		{"> " + inbox, "> " + inbox},
		{"Example: " + inbox, "Example: " + inbox},
		{inbox + " unrelated", inbox + " unrelated"},
	} {
		if got := AssistantText(tc.input, false); got != tc.want {
			t.Errorf("%q => %q, want %q", tc.input, got, tc.want)
		}
	}
	if got := AssistantText("答复\n\n"+inbox[:24], true); got != "答复\n\n" {
		t.Fatalf("showed partial attributes: %q", got)
	}
	const visual = "visualize" + `{"path":"/private/index.html","title":"应用原型"}` + ""
	if got := AssistantPreview(AssistantText("下面是\n"+visual, false)); got != "下面是\n应用原型" {
		t.Fatal(got)
	}
	if got := AssistantText(`::notice{title="![x](https://private.test/)"}`, false); strings.Contains(got, "![") {
		t.Fatal("directive text created active image Markdown")
	}
}
