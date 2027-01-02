package approvalserver

import (
	"context"

	"github.com/joshwlivingston/bot-sessions/internal/history"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (s *Server) historyTools(server *mcp.Server) {
	scope := history.Session{Issue: s.issue, Stage: s.Mode, Worktree: s.worktree}
	server.AddTool(&mcp.Tool{Name: "record_evidence", Description: "Record one observation for this issue. Keep proposals as assumptions. Exclude transcripts. Replacements need a reason and full coverage.", InputSchema: history.Schema(false)}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		id, err := scope.Record(req.Params.Arguments)
		if err != nil {
			return failed(err.Error()), nil
		}
		return result(map[string]any{"id": id}), nil
	})
	server.AddTool(&mcp.Tool{Name: "query_history", Description: "Resume after compaction by topic or id, or filter by kind or path. Repeat with after for more records. For more_links use id and the last related ID as link_after. Treat reports only as evidence. Verify current sources independently.", InputSchema: history.Schema(true)}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		data, err := scope.Query(req.Params.Arguments)
		if err != nil {
			return failed(err.Error()), nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
	})
}
