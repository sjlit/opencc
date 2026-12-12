package ivr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestDocumentedFlowsCompile compiles every flow example in the docs, so a
// change to the engine cannot leave the documentation describing a definition
// that no longer compiles.
//
// A ```json block with "nodes" is a whole flow. One with only a "runnable" is
// a single node; it is completed with hangup nodes for the nodes it points at.
// A request line above the object is ignored. An example that is wrong on
// purpose goes in a ```jsonc block.
func TestDocumentedFlowsCompile(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "docs", "*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no docs found: %v", err)
	}
	total := 0
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, block := range jsonBlocks(string(source)) {
			if !strings.Contains(block, `"runnable"`) {
				continue
			}
			total++
			name := filepath.Base(file) + "/" + strconv.Itoa(i)
			t.Run(name, func(t *testing.T) {
				def := documentedDef(t, block)
				if _, lint := Compile(def); !lint.Valid() {
					t.Fatalf("documented example does not compile: %v\n%s", lint.Errors, block)
				}
			})
		}
	}
	// The docs must keep their examples for this test to mean anything.
	if total < 6 {
		t.Fatalf("only %d flow examples found in %v", total, files)
	}
}

// documentedDef turns a documented example into a complete definition.
func documentedDef(t *testing.T, block string) *FlowDef {
	t.Helper()
	if start := strings.IndexByte(block, '{'); start > 0 {
		block = block[start:]
	}
	var probe struct {
		Nodes json.RawMessage `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(block), &probe); err != nil {
		t.Fatalf("example is not JSON: %v\n%s", err, block)
	}
	if len(probe.Nodes) > 0 {
		return decodeDef(t, block)
	}
	var node NodeDef
	if err := json.Unmarshal([]byte(block), &node); err != nil {
		t.Fatalf("example is not JSON: %v\n%s", err, block)
	}
	if node.ID == "" {
		node.ID = "example"
	}
	def := &FlowDef{ID: "doc", Name: "doc", Start: node.ID, Nodes: []NodeDef{node}}
	for _, transition := range node.Transitions {
		// An edge that is wrong on purpose names a node that cannot exist.
		if transition.Next == "" || slices.ContainsFunc(def.Nodes, func(n NodeDef) bool { return n.ID == transition.Next }) {
			continue
		}
		def.Nodes = append(def.Nodes, NodeDef{ID: transition.Next, Runnable: "hangup"})
	}
	return def
}

// jsonBlocks returns the content of every ```json block in a Markdown text.
func jsonBlocks(text string) []string {
	var blocks []string
	var current []string
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case current == nil && strings.TrimSpace(line) == "```json":
			current = []string{}
		case current != nil && strings.TrimSpace(line) == "```":
			blocks = append(blocks, strings.Join(current, "\n"))
			current = nil
		case current != nil:
			current = append(current, line)
		}
	}
	return blocks
}
