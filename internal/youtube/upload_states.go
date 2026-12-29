package youtube

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// UploadState is a point-in-time owner read. An absent ID is unverified.
type UploadState struct {
	ID                string
	Snippet           struct{ ChannelID string }
	Status            struct{ UploadStatus, PrivacyStatus, PublishAt string }
	ProcessingDetails struct{ ProcessingStatus string }
	FileDetails       struct{ FileSize string }
}

// ReadUploadStates reads only status and file identity fields. Never accept a
// public result belonging to a different channel as evidence of an upload.
func (c Client) ReadUploadStates(ctx context.Context, account Account, ids []string) (map[string]UploadState, error) {
	out := make(map[string]UploadState)
	for _, id := range ids {
		if !readbackID.MatchString(id) {
			return nil, fmt.Errorf("invalid YouTube video ID")
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return nil, err
	}
	channels, err := c.authenticatedChannelIDs(ctx, client, access)
	if err != nil {
		return nil, err
	}
	for len(ids) > 0 {
		batch := ids[:min(50, len(ids))]
		ids = ids[len(batch):]
		q := url.Values{"id": {strings.Join(batch, ",")}, "part": {"snippet,status,processingDetails,fileDetails"}, "fields": {"items(id,snippet/channelId,status(uploadStatus,privacyStatus,publishAt),processingDetails/processingStatus,fileDetails/fileSize)"}}
		var resp struct{ Items []UploadState }
		if err := c.requestJSON(ctx, client, http.MethodGet, access, c.apiBase()+"/videos?"+q.Encode(), nil, &resp, "verify uploads"); err != nil {
			return nil, err
		}
		for _, item := range resp.Items {
			if containsString(batch, item.ID) && containsString(channels, item.Snippet.ChannelID) {
				out[item.ID] = item
			}
		}
	}
	return out, nil
}
