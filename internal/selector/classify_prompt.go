package selector

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"frugal-llm/internal/model"
)

// Tier represents the classification hierarchy level for prompt segments.
type Tier int

const (
	TierUser Tier = iota
	TierSystem
	TierAssistant
	TierTool
)

// Segment represents a single role-labeled part of a conversation.
type Segment struct {
	Tier  Tier
	Label string // e.g. "[User]", "[System]", "[Assistant]", "[Tool call: shell]", "[Tool result]"
	Text  string
}

const (
	segmentSeparator   = "\n---\n"
	truncTailMarker    = "… [truncated]"
	truncMiddleMarker  = "… [truncated] …"
)

// Render formats a Segment into its string representation.
func (s Segment) Render() string {
	text := strings.TrimSpace(s.Text)
	if s.Label != "" && text != "" {
		return s.Label + " " + text
	}
	if s.Label != "" {
		return s.Label
	}
	return text
}

func joinItems(items []string) string {
	return strings.Join(items, segmentSeparator)
}

func calcItemsRuneCount(items []string) int {
	if len(items) == 0 {
		return 0
	}
	total := 0
	for _, it := range items {
		total += utf8.RuneCountInString(it)
	}
	total += (len(items) - 1) * utf8.RuneCountInString(segmentSeparator)
	return total
}

// BuildClassificationPrompt trims and formats conversation segments into a single flattened prompt
// that fits within maxChars (counted in runes) using tiered trimming and fair-share budget splitting.
func BuildClassificationPrompt(segs []Segment, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 2000
	}

	active := make([]Segment, 0, len(segs))
	for _, s := range segs {
		if s.Render() != "" {
			active = append(active, s)
		}
	}
	if len(active) == 0 {
		return ""
	}

	renderAll := func(list []Segment) []string {
		out := make([]string, len(list))
		for i, s := range list {
			out[i] = s.Render()
		}
		return out
	}

	// Step 1: Fits as-is?
	if items := renderAll(active); calcItemsRuneCount(items) <= maxChars {
		return joinItems(items)
	}

	// Step 2: Drop low-value segments (T3 Tools oldest-first, then T2 Assistant oldest-first)
	for _, dropTier := range []Tier{TierTool, TierAssistant} {
		for i := 0; i < len(active); {
			if active[i].Tier == dropTier {
				active = append(active[:i], active[i+1:]...)
				if items := renderAll(active); calcItemsRuneCount(items) <= maxChars {
					return joinItems(items)
				}
			} else {
				i++
			}
		}
	}

	// Step 3: Only T0 (User) + T1 (System) remain; split budget via fair-share
	var systemSegs, userSegs []Segment
	for _, s := range active {
		if s.Tier == TierSystem {
			systemSegs = append(systemSegs, s)
		} else if s.Tier == TierUser {
			userSegs = append(userSegs, s)
		}
	}

	S := calcItemsRuneCount(renderAll(systemSegs))
	U := calcItemsRuneCount(renderAll(userSegs))

	sepReserve := 0
	if S > 0 && U > 0 {
		sepReserve = utf8.RuneCountInString(segmentSeparator)
	}
	BPrime := max(0, maxChars-sepReserve)

	// Fair-share budget split: S' = min(S, max(B'/2, B' - U)), U' = min(U, B' - S')
	SPrime := max(0, min(S, max(BPrime/2, BPrime-U)))
	UPrime := max(0, min(U, BPrime-SPrime))

	trimmedSystem := trimSystemSegments(systemSegs, SPrime)
	trimmedUser := trimUserSegments(userSegs, UPrime)

	var finalItems []string
	sysIdx, userIdx := 0, 0
	for _, s := range active {
		if s.Tier == TierSystem && sysIdx < len(trimmedSystem) {
			finalItems = append(finalItems, trimmedSystem[sysIdx])
			sysIdx++
		} else if s.Tier == TierUser && userIdx < len(trimmedUser) {
			finalItems = append(finalItems, trimmedUser[userIdx])
			userIdx++
		}
	}

	result := joinItems(finalItems)
	if resRunes := []rune(result); len(resRunes) > maxChars {
		return string(resRunes[:maxChars])
	}
	return result
}

func trimSystemSegments(segs []Segment, budget int) []string {
	if len(segs) == 0 || budget <= 0 {
		return nil
	}

	var rendered []string
	for _, s := range segs {
		rendered = append(rendered, s.Render())
	}

	if calcItemsRuneCount(rendered) <= budget {
		return rendered
	}

	markerRunes := utf8.RuneCountInString(truncTailMarker)
	var out []string
	remBudget := budget

	for i, r := range rendered {
		if remBudget <= 0 {
			break
		}
		costPerSep := 0
		if i < len(rendered)-1 {
			costPerSep = utf8.RuneCountInString(segmentSeparator)
		}

		rLen := utf8.RuneCountInString(r)
		if rLen+costPerSep <= remBudget {
			out = append(out, r)
			remBudget -= (rLen + costPerSep)
		} else {
			avail := remBudget
			if avail > markerRunes {
				keepHead := min(avail-markerRunes, utf8.RuneCountInString(r))
				runes := []rune(r)
				out = append(out, string(runes[:keepHead])+truncTailMarker)
			} else if avail > 0 {
				mRunes := []rune(truncTailMarker)
				out = append(out, string(mRunes[:avail]))
			}
			break
		}
	}
	return out
}

func trimUserSegments(segs []Segment, budget int) []string {
	if len(segs) == 0 || budget <= 0 {
		return nil
	}

	var rendered []string
	for _, s := range segs {
		rendered = append(rendered, s.Render())
	}

	if calcItemsRuneCount(rendered) <= budget {
		return rendered
	}

	// Single user message: head and tail with middle cut
	if len(rendered) == 1 {
		return []string{trimSingleOversizedMessage(rendered[0], budget)}
	}

	// Multiple user messages: fair share between Initial Goal (first msg) and Recent msgs
	sepLen := utf8.RuneCountInString(segmentSeparator)
	availBudget := max(0, budget-sepLen)

	u0 := rendered[0]
	u0Len := utf8.RuneCountInString(u0)

	recentMsgs := rendered[1:]
	RLen := calcItemsRuneCount(recentMsgs)

	IPrime := max(0, min(u0Len, max(availBudget/2, availBudget-RLen)))
	RPrime := max(0, availBudget-IPrime)

	trimmedU0 := u0
	if u0Len > IPrime {
		trimmedU0 = trimSingleOversizedMessage(u0, IPrime)
	}

	// Fill recent messages newest-first within RPrime
	var chosenRecent []string
	usedR := 0

	for i := len(recentMsgs) - 1; i >= 0; i-- {
		msg := recentMsgs[i]
		msgLen := utf8.RuneCountInString(msg)
		needed := msgLen
		if len(chosenRecent) > 0 {
			needed += sepLen
		}

		if usedR+needed <= RPrime {
			chosenRecent = append([]string{msg}, chosenRecent...)
			usedR += needed
		} else {
			if len(chosenRecent) == 0 && RPrime > 0 {
				chosenRecent = []string{trimSingleOversizedMessage(msg, RPrime)}
			}
			break
		}
	}

	var result []string
	if trimmedU0 != "" {
		result = append(result, trimmedU0)
	}
	result = append(result, chosenRecent...)
	return result
}

func trimSingleOversizedMessage(msg string, budget int) string {
	msgRunes := []rune(msg)
	if len(msgRunes) <= budget {
		return msg
	}
	markerRunes := []rune(truncMiddleMarker)
	markerLen := len(markerRunes)

	if budget <= markerLen {
		if budget <= 0 {
			return ""
		}
		return string(markerRunes[:budget])
	}

	avail := budget - markerLen
	headLen := avail / 2
	tailLen := avail - headLen

	head := string(msgRunes[:headLen])
	tail := string(msgRunes[len(msgRunes)-tailLen:])
	return head + truncMiddleMarker + tail
}

// ChatMessagesToSegments converts chat completions messages into classification Segments.
func ChatMessagesToSegments(msgs []model.ChatMessage) []Segment {
	var segs []Segment

	for _, m := range msgs {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		content := strings.TrimSpace(m.Content)

		switch role {
		case "system", "developer":
			if content != "" {
				segs = append(segs, Segment{Tier: TierSystem, Label: "[System]", Text: content})
			}
		case "user":
			if content != "" {
				segs = append(segs, Segment{Tier: TierUser, Label: "[User]", Text: content})
			}
		case "assistant":
			if content != "" {
				segs = append(segs, Segment{Tier: TierAssistant, Label: "[Assistant]", Text: content})
			}
			if m.ToolCalls != nil {
				segs = append(segs, parseChatToolCalls(m.ToolCalls)...)
			}
		case "tool":
			if content != "" {
				segs = append(segs, Segment{Tier: TierTool, Label: "[Tool result]", Text: content})
			}
		}
	}

	return segs
}

func parseChatToolCalls(raw interface{}) []Segment {
	var segs []Segment
	data, err := json.Marshal(raw)
	if err != nil {
		return segs
	}

	var list []struct {
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}

	if err := json.Unmarshal(data, &list); err == nil {
		for _, tc := range list {
			name := strings.TrimSpace(tc.Function.Name)
			if name == "" {
				name = "unknown"
			}
			label := fmt.Sprintf("[Tool call: %s]", name)
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: label,
				Text:  strings.TrimSpace(tc.Function.Arguments),
			})
		}
	}
	return segs
}

// ResponsesInputToSegments converts a Responses API request's instructions and input into classification Segments.
func ResponsesInputToSegments(instructions string, rawInput json.RawMessage) ([]Segment, error) {
	var segs []Segment

	if strings.TrimSpace(instructions) != "" {
		segs = append(segs, Segment{Tier: TierSystem, Label: "[System]", Text: strings.TrimSpace(instructions)})
	}

	if len(rawInput) == 0 || string(rawInput) == "null" {
		return segs, nil
	}

	// 1. String input
	var strInput string
	if err := json.Unmarshal(rawInput, &strInput); err == nil {
		if strings.TrimSpace(strInput) != "" {
			segs = append(segs, Segment{Tier: TierUser, Label: "[User]", Text: strings.TrimSpace(strInput)})
		}
		return segs, nil
	}

	// 2. Array input
	var rawItems []json.RawMessage
	if err := json.Unmarshal(rawInput, &rawItems); err != nil {
		return nil, fmt.Errorf("invalid responses input: %w", err)
	}

	for _, item := range rawItems {
		var head struct {
			Type string `json:"type"`
			Role string `json:"role"`
		}
		_ = json.Unmarshal(item, &head)

		itemType := strings.ToLower(strings.TrimSpace(head.Type))
		itemRole := strings.ToLower(strings.TrimSpace(head.Role))

		if itemType == "message" || (itemType == "" && itemRole != "") {
			text := extractResponsesMessageText(item)
			switch itemRole {
			case "system", "developer":
				if text != "" {
					segs = append(segs, Segment{Tier: TierSystem, Label: "[System]", Text: text})
				}
			case "assistant":
				if text != "" {
					segs = append(segs, Segment{Tier: TierAssistant, Label: "[Assistant]", Text: text})
				}
			default: // "user" or default
				if text != "" {
					segs = append(segs, Segment{Tier: TierUser, Label: "[User]", Text: text})
				}
			}
			continue
		}

		switch itemType {
		case "function_call":
			var fc struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}
			_ = json.Unmarshal(item, &fc)
			name := strings.TrimSpace(fc.Name)
			if name == "" {
				name = "unknown"
			}
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: fmt.Sprintf("[Tool call: %s]", name),
				Text:  strings.TrimSpace(fc.Arguments),
			})

		case "function_call_output":
			var fco struct {
				Output string `json:"output"`
			}
			_ = json.Unmarshal(item, &fco)
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: "[Tool result]",
				Text:  strings.TrimSpace(fco.Output),
			})

		case "custom_tool_call":
			var ctc struct {
				Name      string `json:"name"`
				Input     string `json:"input"`
				Arguments string `json:"arguments"`
			}
			_ = json.Unmarshal(item, &ctc)
			name := strings.TrimSpace(ctc.Name)
			if name == "" {
				name = "unknown"
			}
			arg := ctc.Input
			if arg == "" {
				arg = ctc.Arguments
			}
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: fmt.Sprintf("[Tool call: %s]", name),
				Text:  strings.TrimSpace(arg),
			})

		case "custom_tool_call_output":
			var ctco struct {
				Output string `json:"output"`
			}
			_ = json.Unmarshal(item, &ctco)
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: "[Tool result]",
				Text:  strings.TrimSpace(ctco.Output),
			})

		case "local_shell_call":
			var lsc struct {
				Command string          `json:"command"`
				Action  json.RawMessage `json:"action"`
			}
			_ = json.Unmarshal(item, &lsc)
			cmd := strings.TrimSpace(lsc.Command)
			if cmd == "" && len(lsc.Action) > 0 {
				var actStr string
				if json.Unmarshal(lsc.Action, &actStr) == nil {
					cmd = strings.TrimSpace(actStr)
				} else {
					var actObj struct {
						Command []string `json:"command"`
					}
					if json.Unmarshal(lsc.Action, &actObj) == nil {
						cmd = strings.TrimSpace(strings.Join(actObj.Command, " "))
					}
				}
			}
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: "[Tool call: shell]",
				Text:  cmd,
			})

		case "local_shell_call_output":
			var lsco struct {
				Output string `json:"output"`
			}
			_ = json.Unmarshal(item, &lsco)
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: "[Tool result]",
				Text:  strings.TrimSpace(lsco.Output),
			})

		case "web_search_call":
			var wsc struct {
				Query string `json:"query"`
			}
			_ = json.Unmarshal(item, &wsc)
			segs = append(segs, Segment{
				Tier:  TierTool,
				Label: "[Tool call: web_search]",
				Text:  strings.TrimSpace(wsc.Query),
			})

		case "reasoning":
			var rObj struct {
				Summary          json.RawMessage `json:"summary"`
				EncryptedContent string          `json:"encrypted_content"`
			}
			_ = json.Unmarshal(item, &rObj)
			// Exclude encrypted reasoning
			if rObj.EncryptedContent != "" {
				continue
			}
			summaryText := extractSummaryText(rObj.Summary)
			if summaryText != "" {
				segs = append(segs, Segment{
					Tier:  TierTool,
					Label: "[Tool result]",
					Text:  summaryText,
				})
			}
		}
		// Unknown types are ignored
	}

	return segs, nil
}

func extractResponsesMessageText(item json.RawMessage) string {
	var msg struct {
		Content    json.RawMessage `json:"content"`
		OutputText string          `json:"output_text"`
		Text       string          `json:"text"`
	}
	_ = json.Unmarshal(item, &msg)

	if len(msg.Content) > 0 && string(msg.Content) != "null" {
		var str string
		if err := json.Unmarshal(msg.Content, &str); err == nil {
			return strings.TrimSpace(str)
		}

		var parts []struct {
			Type     string      `json:"type"`
			Text     string      `json:"text"`
			ImageURL interface{} `json:"image_url"`
		}
		if err := json.Unmarshal(msg.Content, &parts); err == nil {
			var sb strings.Builder
			for _, p := range parts {
				pType := strings.ToLower(p.Type)
				if pType == "input_text" || pType == "text" || pType == "output_text" {
					if p.Text != "" {
						if sb.Len() > 0 {
							sb.WriteString("\n")
						}
						sb.WriteString(strings.TrimSpace(p.Text))
					}
				} else if pType == "input_image" || pType == "image" || p.ImageURL != nil {
					if sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString("[image]")
				}
			}
			return sb.String()
		}
	}

	if msg.OutputText != "" {
		return strings.TrimSpace(msg.OutputText)
	}
	if msg.Text != "" {
		return strings.TrimSpace(msg.Text)
	}
	return ""
}

func extractSummaryText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return strings.TrimSpace(str)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var sb strings.Builder
		for _, p := range parts {
			if p.Text != "" {
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				sb.WriteString(strings.TrimSpace(p.Text))
			}
		}
		return sb.String()
	}
	return ""
}
