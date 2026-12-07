package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Expected mapping follows bh-daemon/src/acp/types.rs parse_prompt_blocks.
func TestAcpPromptInputResourceAndImageFixture(t *testing.T) {
	const input = `[{"type":"text","text":"Review"},{"type":"resource","resource":{"uri":"file:///note.txt","text":"notes"}},{"type":"resource","resource":{"uri":"","text":"inline"}},{"type":"image","data":"AAEC/w==","mimeType":"image/png"}]`
	var blocks []any
	if err := json.Unmarshal([]byte(input), &blocks); err != nil {
		t.Fatal(err)
	}
	text, images, err := AcpParsePromptBlocks(blocks)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Review\nfile:///note.txt\nnotes\n\ninline" || !reflect.DeepEqual(images, []AcpImageBlock{{Data: "AAEC/w==", MimeType: "image/png"}}) {
		t.Fatalf("got text %q and images %#v", text, images)
	}
}
