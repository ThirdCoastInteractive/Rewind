package mcp

import (
	"context"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerClockTools(srv *mcpsdk.Server) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "current_time",
		Description: "Return today's date and the current time. Call this before assigning a year. Do not assume 2024. A video's year is its upload_date or words spoken in that video.",
	}, func(context.Context, *mcpsdk.CallToolRequest, *struct{}) (*mcpsdk.CallToolResult, any, error) {
		now := time.Now()
		return jsonResult(map[string]any{
			"date":     now.Format("2006-01-02"),
			"time":     now.Format("15:04:05"),
			"weekday":  now.Weekday().String(),
			"timezone": now.Location().String(),
			"rfc3339":  now.Format(time.RFC3339),
		})
	})
}
