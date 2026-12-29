package admin

import (
	"crypto/hmac"
	"fmt"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"net/http"
	"os"
	"strconv"
	"strings"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/internal/publicurl"
	"thirdcoast.systems/rewind/internal/youtube"
	"time"
)

const youtubeStateCookie = "rewind_youtube_oauth"
const youtubeStateTTL = 10 * time.Minute

func youtubeRedirectURI(_ echo.Context) string {
	value, err := publicurl.Absolute("/admin/youtube/callback")
	if err != nil {
		return ""
	}
	return value
}
func newYouTubeState(accountID, userID string, now time.Time) (string, error) {
	secret := strings.TrimSpace(os.Getenv("SESSION_SECRET"))
	if secret == "" {
		return "", fmt.Errorf("session secret required")
	}
	payload := accountID + ":" + userID + ":" + strconv.FormatInt(now.Add(youtubeStateTTL).Unix(), 10) + ":" + uuid.NewString()
	return youtube.SignState(secret, payload), nil
}
func validateYouTubeState(c echo.Context, sm *auth.SessionManager, now time.Time) (string, error) {
	if sm == nil || sm.GetAccessLevel(c.Request()) != auth.AccessAdmin {
		return "", fmt.Errorf("administrator required")
	}
	userID, _, err := sm.GetSession(c.Request())
	if err != nil {
		return "", err
	}
	state := c.QueryParam("state")
	cookie, err := c.Cookie(youtubeStateCookie)
	if err != nil || !hmac.Equal([]byte(cookie.Value), []byte(state)) {
		return "", fmt.Errorf("invalid oauth state")
	}
	secret := strings.TrimSpace(os.Getenv("SESSION_SECRET"))
	if secret == "" {
		return "", fmt.Errorf("session secret required")
	}
	payload, err := youtube.ParseState(secret, state)
	if err != nil {
		return "", err
	}
	parts := strings.Split(payload, ":")
	if len(parts) != 4 || parts[1] != userID || parts[3] == "" {
		return "", fmt.Errorf("invalid oauth state")
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || !time.Unix(exp, 0).After(now) || time.Unix(exp, 0).After(now.Add(youtubeStateTTL)) {
		return "", fmt.Errorf("expired oauth state")
	}
	if _, err = uuid.Parse(parts[0]); err != nil {
		return "", fmt.Errorf("invalid oauth account")
	}
	return parts[0], nil
}
func setYouTubeStateCookie(c echo.Context, state string, now time.Time) {
	age := int(youtubeStateTTL / time.Second)
	expires := now.Add(youtubeStateTTL)
	if state == "" {
		age = -1
		expires = time.Unix(1, 0)
	}
	c.SetCookie(&http.Cookie{Name: youtubeStateCookie, Value: state, Path: "/admin/youtube", HttpOnly: true, Secure: strings.HasPrefix(youtubeRedirectURI(c), "https://"), SameSite: http.SameSiteLaxMode, MaxAge: age, Expires: expires})
}
