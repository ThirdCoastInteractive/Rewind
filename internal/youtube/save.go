package youtube

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// SavedAccount is the public view of a YouTube OAuth row. Tokens are omitted.
type SavedAccount struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	ChannelID string `json:"channel_id,omitempty"`
	Active    bool   `json:"active"`
	Connected bool   `json:"connected"`
}

// SaveAccount stores client credentials. An empty refresh token can be filled
// later by the OAuth callback. Secrets are not returned.
func SaveAccount(ctx context.Context, q *db.Queries, label string, channelID pgtype.UUID, clientID, clientSecret, refreshToken string) (SavedAccount, error) {
	if q == nil {
		return SavedAccount{}, fmt.Errorf("database is required")
	}
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	refreshToken = strings.TrimSpace(refreshToken)
	label = strings.TrimSpace(label)
	if clientID == "" || clientSecret == "" {
		return SavedAccount{}, fmt.Errorf("client_id and client_secret are required")
	}
	if len(clientID) > 400 || len(clientSecret) > 400 || len(refreshToken) > 2000 || len(label) > 200 {
		return SavedAccount{}, fmt.Errorf("youtube credential is too long")
	}
	row, err := q.InsertYouTubeAccount(ctx, &db.InsertYouTubeAccountParams{
		Label:        label,
		ChannelID:    channelID,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RefreshToken: refreshToken,
	})
	if err != nil || row == nil {
		return SavedAccount{}, err
	}
	return savedFromInsert(row, refreshToken != ""), nil
}

func ListAccounts(ctx context.Context, q *db.Queries) ([]SavedAccount, error) {
	if q == nil {
		return nil, fmt.Errorf("database is required")
	}
	rows, err := q.ListYouTubeAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SavedAccount, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		item := SavedAccount{
			ID:        row.ID.String(),
			Label:     row.Label,
			Active:    row.Active,
			Connected: row.Connected,
		}
		if row.ChannelID.Valid {
			item.ChannelID = row.ChannelID.String()
		}
		out = append(out, item)
	}
	return out, nil
}

func savedFromInsert(row *db.InsertYouTubeAccountRow, connected bool) SavedAccount {
	item := SavedAccount{
		ID:        row.ID.String(),
		Label:     row.Label,
		Active:    row.Active,
		Connected: connected,
	}
	if row.ChannelID.Valid {
		item.ChannelID = row.ChannelID.String()
	}
	return item
}
