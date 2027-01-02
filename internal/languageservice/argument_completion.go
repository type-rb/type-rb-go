package languageservice

import "github.com/type-rb/type-rb-go/internal/lexer"

// Offer labels only at the beginning of an argument. A comma inside an
// array, another call or a block does not advance this parameter list.
func argumentLabels(request CompletionRequest, replacement OffsetRange) []CompletionItem {
	raw, _ := lexer.Lex([]byte(request.Source))
	tokens := completionTokens(raw)
	at := 0
	for at < len(tokens) && tokens[at].Span.Start.Offset < replacement.Start {
		at++
	}
	// A line comment between arguments does not consume the next slot.
	if at == 0 || tokens[at-1].Lexeme != "(" && tokens[at-1].Lexeme != "," {
		return nil
	}
	classifyLiteralNames(tokens[:at], request.Context.literalNames)
	open := innermostOpenCall(tokens[:at])
	if open < 1 || declarationParameterList(tokens, open) || !inCallArguments(tokens[open+1:at]) {
		return nil
	}
	preceding := splitCompletionArguments(tokens[open+1 : at])
	if len(preceding[len(preceding)-1]) != 0 {
		return nil
	}
	if open >= 3 && (tokens[open-2].Lexeme == "." || tokens[open-2].Lexeme == "::") {
		end := tokens[open-2].Span.Start.Offset
		receiver := request.Source[receiverStart(request.Source, end):end]
		request.Context = memberCandidateContext(request, receiver)
	}
	callee, ok := completionCallSymbol(tokens, open, request)
	if !ok || callee.Call == nil {
		return nil
	}
	close := completionMatchingClose(tokens, open)
	if close < 0 {
		close = len(tokens)
	}
	current := len(preceding) - 1
	used := map[string]bool{}
	positional := 0
	colon := false
	for i, arg := range splitCompletionArguments(tokens[open+1 : close]) {
		label, _ := completionKeywordArgument(arg)
		switch {
		case i == current:
			colon = label != ""
		case label != "":
			used[label] = true
		case i < current && len(arg) > 0:
			positional++
		}
	}
	edits := importEdits(request.Source, callee.Import)
	var result []CompletionItem
	for _, param := range callee.Call.Parameters {
		if !param.Keyword {
			if positional > 0 {
				positional--
			} else if !param.Optional {
				return nil
			}
			continue
		}
		if param.Name == "" || used[param.Name] {
			continue
		}
		insertion := param.Name
		if !colon {
			insertion += ": "
		}
		result = append(result, CompletionItem{Kind: CompletionParameter, Label: param.Name + ":",
			Detail: param.Label, InsertText: insertion, Replacement: replacement, AdditionalEdits: edits})
	}
	return result
}
