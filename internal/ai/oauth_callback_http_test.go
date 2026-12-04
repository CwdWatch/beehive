package ai

import (
	"strings"
	"testing"
)

func TestCallbackHelpersDecodeAndEscape(t *testing.T) {
	if got := QueryParam("code=a+b&state=abc%20d", "state"); got == nil || *got != "abc d" {
		t.Fatalf("state=%v", got)
	}
	if got := QueryParam("code&state=2", "code"); got == nil || *got != "" {
		t.Fatalf("bare query value=%v", got)
	}
	if got := QueryParam("code=bad%2", "code"); got == nil || *got != "bad%2" {
		t.Fatalf("malformed escape=%v", got)
	}
	page := ErrorPage("<script>&\"'</script>", strPtr("<b>"))
	if !strings.Contains(page, "&lt;script&gt;&amp;&quot;&#39;&lt;/script&gt;") || strings.Contains(page, "<script>") {
		t.Fatalf("unsafe page: %s", page)
	}
}
func strPtr(v string) *string { return &v }
