package youtube

import (
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"thirdcoast.systems/rewind/internal/db"
)

// PickAccount chooses the OAuth row for an upload.
// A channel id prefers that channel, then an account with no channel.
// With no channel id, an unscoped account is used, or the only active account.
func PickAccount(rows []*db.ListActiveYouTubeCredentialsRow, channelID pgtype.UUID) (Account, error) {
	var unscoped *db.ListActiveYouTubeCredentialsRow
	var matched *db.ListActiveYouTubeCredentialsRow
	active := make([]*db.ListActiveYouTubeCredentialsRow, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.RefreshToken == "" || row.ClientID == "" || row.ClientSecret == "" {
			continue
		}
		active = append(active, row)
		if !row.ChannelID.Valid && unscoped == nil {
			unscoped = row
		}
		if channelID.Valid && row.ChannelID.Valid && row.ChannelID.Bytes == channelID.Bytes && matched == nil {
			matched = row
		}
	}
	chosen := matched
	if chosen == nil {
		chosen = unscoped
	}
	if chosen == nil && !channelID.Valid && len(active) == 1 {
		chosen = active[0]
	}
	if chosen == nil {
		return Account{}, fmt.Errorf("youtube_not_configured")
	}
	return Account{
		ID:           chosen.ID,
		ClientID:     chosen.ClientID,
		ClientSecret: chosen.ClientSecret,
		RefreshToken: chosen.RefreshToken,
	}, nil
}
