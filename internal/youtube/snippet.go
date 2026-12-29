package youtube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// VideoSnippet is the title, description, tags, and category stored on YouTube.
type VideoSnippet struct {
	VideoID     string   `json:"video_id"`
	ChannelID   string   `json:"channel_id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	CategoryID  string   `json:"category_id"`
}

// VideoSnippetUpdate names the snippet fields to change. A nil field keeps the current value.
type VideoSnippetUpdate struct {
	Title       *string
	Description *string
	Tags        *[]string
	CategoryID  *string
}

type wireSnippet struct {
	ChannelID   string   `json:"channelId"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	CategoryID  string   `json:"categoryId"`
}

type ownedVideo struct {
	ID          string
	ChannelID   string
	Title       string
	Description string
	Tags        []string
	CategoryID  string
}

// UpdateVideoSnippet changes title, description, tags, or category on a video
// the connected account owns. Omitted fields stay as YouTube currently stores them.
func (c Client) UpdateVideoSnippet(ctx context.Context, account Account, videoID string, update VideoSnippetUpdate) (VideoSnippet, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return VideoSnippet{}, fmt.Errorf("YouTube video id is required")
	}
	if update.Title == nil && update.Description == nil && update.Tags == nil && update.CategoryID == nil {
		return VideoSnippet{}, fmt.Errorf("set title, description, tags, or category_id")
	}
	client, access, err := c.authorizedClient(ctx, account)
	if err != nil {
		return VideoSnippet{}, err
	}
	current, err := c.readOwnedVideo(ctx, client, access, videoID)
	if err != nil {
		return VideoSnippet{}, err
	}
	title := current.Title
	if update.Title != nil {
		title = strings.TrimSpace(*update.Title)
	}
	if title == "" || len([]rune(title)) > 100 {
		return VideoSnippet{}, fmt.Errorf("title is required and must be at most 100 characters")
	}
	description := current.Description
	if update.Description != nil {
		description = *update.Description
	}
	if len([]rune(description)) > maxDescription {
		return VideoSnippet{}, fmt.Errorf("description must be at most 5000 characters")
	}
	tags := append([]string(nil), current.Tags...)
	if update.Tags != nil {
		tags = append([]string(nil), (*update.Tags)...)
	}
	if tags == nil {
		tags = []string{}
	}
	category := strings.TrimSpace(current.CategoryID)
	if update.CategoryID != nil {
		category = strings.TrimSpace(*update.CategoryID)
	}
	if category == "" {
		return VideoSnippet{}, fmt.Errorf("category_id is required")
	}
	body, err := json.Marshal(map[string]any{
		"id": videoID,
		"snippet": map[string]any{
			"title":       title,
			"description": description,
			"tags":        tags,
			"categoryId":  category,
		},
	})
	if err != nil {
		return VideoSnippet{}, fmt.Errorf("could not encode YouTube video update")
	}
	var updated struct {
		ID      string      `json:"id"`
		Snippet wireSnippet `json:"snippet"`
	}
	if err := c.requestJSON(ctx, client, http.MethodPut, access, c.apiBase()+"/videos?part=snippet", body, &updated, "update YouTube video"); err != nil {
		return VideoSnippet{}, err
	}
	if updated.ID == "" {
		updated.ID = videoID
		updated.Snippet = wireSnippet{ChannelID: current.ChannelID, Title: title, Description: description, Tags: tags, CategoryID: category}
	}
	return snippetFromWire(updated.ID, updated.Snippet), nil
}

func (c Client) readOwnedVideo(ctx context.Context, client *http.Client, access, videoID string) (ownedVideo, error) {
	channels, err := c.authenticatedChannelIDs(ctx, client, access)
	if err != nil {
		return ownedVideo{}, err
	}
	var response struct {
		Items []struct {
			ID      string      `json:"id"`
			Snippet wireSnippet `json:"snippet"`
		} `json:"items"`
	}
	endpoint := c.apiBase() + "/videos?part=snippet&id=" + url.QueryEscape(videoID)
	if err := c.requestJSON(ctx, client, http.MethodGet, access, endpoint, nil, &response, "read YouTube video"); err != nil {
		return ownedVideo{}, err
	}
	if len(response.Items) != 1 || response.Items[0].ID != videoID || !containsString(channels, strings.TrimSpace(response.Items[0].Snippet.ChannelID)) {
		return ownedVideo{}, fmt.Errorf("YouTube video %q was not found on a channel owned by the connected account", videoID)
	}
	item := response.Items[0]
	return ownedVideo{
		ID:          item.ID,
		ChannelID:   item.Snippet.ChannelID,
		Title:       item.Snippet.Title,
		Description: item.Snippet.Description,
		Tags:        item.Snippet.Tags,
		CategoryID:  item.Snippet.CategoryID,
	}, nil
}

func snippetFromWire(id string, snippet wireSnippet) VideoSnippet {
	tags := snippet.Tags
	if tags == nil {
		tags = []string{}
	}
	return VideoSnippet{
		VideoID:     id,
		ChannelID:   snippet.ChannelID,
		Title:       snippet.Title,
		Description: snippet.Description,
		Tags:        tags,
		CategoryID:  snippet.CategoryID,
	}
}
