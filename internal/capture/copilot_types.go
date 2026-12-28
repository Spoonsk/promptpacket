package capture

import "encoding/json"

// This file adapts the VS Code/Copilot session storage types from the pinned
// SpecStory copilotide provider (Apache-2.0, tag v2.17.0, commit
// 7f45c94839e725957adc67bb4bd6f02fa9ebac0c; see specstory/NOTICE.md). The
// struct shapes mirror the on-disk chatSessions JSON/JSONL envelopes; usage
// metadata pointers were added from the live Windows field check (some requests
// carry promptTokens/outputTokens in result.metadata).

// VSCodeComposer is the root structure stored in chatSessions/<sessionId>.json
// or reconstructed from a .jsonl update stream.
type VSCodeComposer struct {
	Host              string               `json:"host"`
	SessionID         string               `json:"sessionId"`
	Name              string               `json:"name,omitempty"`
	CustomTitle       string               `json:"customTitle,omitempty"`
	Version           int                  `json:"version"`
	RequesterUsername string               `json:"requesterUsername"`
	ResponderUsername string               `json:"responderUsername"`
	CreationDate      int64                `json:"creationDate"`
	LastMessageDate   int64                `json:"lastMessageDate"`
	InitialLocation   string               `json:"initialLocation"`
	IsImported        bool                 `json:"isImported"`
	Requests          []VSCodeRequestBlock `json:"requests"`
}

// VSCodeRequestBlock represents one conversational turn.
type VSCodeRequestBlock struct {
	RequestID string            `json:"requestId"`
	Timestamp int64             `json:"timestamp"`
	Message   VSCodeMessage     `json:"message"`
	Response  []json.RawMessage `json:"response"`
	Result    VSCodeResult      `json:"result"`
	ModelID   string            `json:"modelId,omitempty"`
}

type VSCodeMessage struct {
	Text  string              `json:"text"`
	Parts []VSCodeMessagePart `json:"parts,omitempty"`
}

type VSCodeMessagePart struct {
	Kind string `json:"kind"`
}

type VSCodeToolInvocationResponse struct {
	Kind              string `json:"kind"`
	ID                string `json:"id,omitempty"`
	ToolID            string `json:"toolId,omitempty"`
	ToolCallID        string `json:"toolCallId,omitempty"`
	Presentation      string `json:"presentation,omitempty"`
	InvocationMessage any    `json:"invocationMessage,omitempty"`
	PastTenseMessage  any    `json:"pastTenseMessage,omitempty"`
	ResultDetails     any    `json:"resultDetails,omitempty"`
}

type VSCodeTextEditGroupResponse struct {
	Kind  string         `json:"kind"`
	Uri   VSCodeUri      `json:"uri"`
	Edits [][]VSCodeEdit `json:"edits"`
	Done  bool           `json:"done,omitempty"`
}

type VSCodeResult struct {
	Metadata VSCodeResultMetadata `json:"metadata"`
	Timings  VSCodeTimings        `json:"timings"`
}

type VSCodeResultMetadata struct {
	ToolCallRounds  []VSCodeToolCallRound           `json:"toolCallRounds,omitempty"`
	ToolCallResults map[string]VSCodeToolCallResult `json:"toolCallResults,omitempty"`
	Messages        []VSCodeMetadataMessage         `json:"messages,omitempty"`
	PromptTokens    *int                            `json:"promptTokens,omitempty"`
	OutputTokens    *int                            `json:"outputTokens,omitempty"`
}

type VSCodeToolCallRound struct {
	Response  string               `json:"response"`
	ToolCalls []VSCodeToolCallInfo `json:"toolCalls"`
}

type VSCodeToolCallInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type VSCodeToolCallResult struct {
	Content []VSCodeToolCallContent `json:"content,omitempty"`
}

type VSCodeToolCallContent struct {
	Value any `json:"value,omitempty"`
}

type VSCodeMetadataMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type VSCodeTimings struct {
	FirstProgress int64 `json:"firstProgress"`
	TotalElapsed  int64 `json:"totalElapsed"`
}

type VSCodeUri struct {
	Scheme string `json:"scheme,omitempty"`
	Path   string `json:"path,omitempty"`
	FSPath string `json:"fsPath,omitempty"`
}

type VSCodeEdit struct {
	Text  string      `json:"text"`
	Range VSCodeRange `json:"range"`
}

type VSCodeRange struct {
	StartLineNumber int `json:"startLineNumber"`
	StartColumn     int `json:"startColumn"`
	EndLineNumber   int `json:"endLineNumber"`
	EndColumn       int `json:"endColumn"`
}
