package gateway

import (
	"encoding/json"
	"slices"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

func (b *promptBuilder) gemini(body []byte) bool {
	type gPart struct {
		Text         string          `json:"text"`
		Thought      bool            `json:"thought"`
		InlineData   json.RawMessage `json:"inlineData"`
		FileData     json.RawMessage `json:"fileData"`
		FunctionCall *struct {
			ID   string          `json:"id"`
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		} `json:"functionCall"`
		FunctionResponse *struct {
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Response json.RawMessage `json:"response"`
		} `json:"functionResponse"`
	}
	var req struct {
		System *struct {
			Parts []gPart `json:"parts"`
		} `json:"systemInstruction"`
		Contents []struct {
			Role  string  `json:"role"`
			Parts []gPart `json:"parts"`
		} `json:"contents"`
		Tools []struct {
			Decls []json.RawMessage `json:"functionDeclarations"`
		} `json:"tools"`
	}
	if fastjson.DecodeView(body, &req) != nil {
		return false
	}
	if req.System != nil {
		for _, p := range req.System.Parts {
			b.systemText(p.Text, "prompt")
		}
	}
	for _, t := range req.Tools {
		for _, d := range t.Decls {
			var n struct {
				Name string `json:"name"`
			}
			_ = fastjson.DecodeView(d, &n)
			b.tool(n.Name, rawTokens(d), d)
		}
	}
	for _, c := range req.Contents {
		if c.Role != "model" && slices.ContainsFunc(c.Parts, func(p gPart) bool { return userSays(p.Text) && p.FunctionResponse == nil }) {
			b.newTurn()
		}
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				// Gemini matches a response to its call by name, or id
				id := p.FunctionCall.ID
				if id == "" {
					id = "name:" + p.FunctionCall.Name
				}
				b.calls[id] = callOf(p.FunctionCall.Name, p.FunctionCall.Args)
				b.chat(tokensOf(p.FunctionCall.Name)+rawTokens(p.FunctionCall.Args), rawPiece("call", p.FunctionCall.Name, p.FunctionCall.Args))
			case p.FunctionResponse != nil:
				id := p.FunctionResponse.ID
				if id == "" {
					id = "name:" + p.FunctionResponse.Name
				}
				if _, ok := b.calls[id]; !ok {
					b.calls[id] = toolCall{name: p.FunctionResponse.Name}
				}
				b.result(id, rawTokens(p.FunctionResponse.Response), rawPiece("result", "", p.FunctionResponse.Response))
			case len(p.InlineData) > 0 || len(p.FileData) > 0:
				b.add(PartFiles, "image", "image", b.image("", p.InlineData), imgPiece(p.InlineData))
			case c.Role == "model":
				role := "assistant"
				if p.Thought {
					role = "thinking"
				}
				b.chat(tokensOf(p.Text), txt(role, p.Text))
			default:
				b.userText(p.Text)
			}
		}
	}
	return true
}
