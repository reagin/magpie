package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// AnswerToolName is the answer tool's name, unless a client's tool has it.
const AnswerToolName = "StructuredOutput"

const answerToolDescription = "Use this tool to give your final answer, as its input, in the shape its input schema asks. Call it once, at the end of your work, instead of answering in words."

// AnswerTool is the tool a request with a schema is answered through, named
// apart from the client's tools.
func AnswerTool(tools []ir.Tool, schema json.RawMessage) ir.Tool {
	name := AnswerToolName
	for n := 2; slices.ContainsFunc(tools, func(t ir.Tool) bool { return t.Name == name }); n++ {
		name = fmt.Sprintf("%s%d", AnswerToolName, n)
	}
	return ir.Tool{Name: name, Description: answerToolDescription, Schema: CLISchema(schema)}
}

// AnswerAsk asks a turn that ended without the answer tool for its call.
func AnswerAsk(name string) string {
	return "Give your final answer now by calling the " + name + " tool, with the answer as its input."
}

// noSchemaLoads refuses every $ref outside the schema itself: a schema is
// the caller's, and nothing it names is fetched or read.
type noSchemaLoads struct{}

func (noSchemaLoads) Load(url string) (any, error) {
	return nil, fmt.Errorf("the schema refers to %s, outside itself", url)
}

// CompileAnswerSchema compiles a request's schema to check the answer
// tool's calls against: as draft-07 without a $schema of its own, as
// Claude Code's -p reads one.
func CompileAnswerSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("the JSON schema isn't valid JSON: %v", err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft7)
	c.UseLoader(noSchemaLoads{})
	const loc = "magpie:answer.json"
	if err := c.AddResource(loc, doc); err != nil {
		return nil, fmt.Errorf("the JSON schema can't be used: %v", err)
	}
	s, err := c.Compile(loc)
	if err != nil {
		return nil, fmt.Errorf("the JSON schema can't be used: %v", err)
	}
	return s, nil
}
