package mcp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SignThumbnailAssetURL returns a short-lived URL scoped to an immutable thumbnail render.
func SignThumbnailAssetURL(thumbnailID, assetID string, now time.Time) (string, error) {
	thumbnailID, assetID = strings.TrimSpace(thumbnailID), strings.TrimSpace(assetID)
	if thumbnailID == "" || assetID == "" || strings.ContainsAny(thumbnailID+assetID, "\r\n/?#&") {
		return "", fmt.Errorf("invalid thumbnail asset identity")
	}
	secret := stitchFrameSecret()
	if secret == "" {
		return "", fmt.Errorf("thumbnail media signing secret is unavailable")
	}
	exp := now.Add(stitchFrameURLTTL).Unix()
	path := thumbnailRenderPath(thumbnailID, assetID)
	q := url.Values{}
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", thumbnailAssetMAC(secret, path, exp))
	return path + "?" + q.Encode(), nil
}

// ValidThumbnailAssetSignature validates a capability scoped to one thumbnail render path.
func ValidThumbnailAssetSignature(thumbnailID, assetID, expText, signature string, now time.Time) bool {
	secret := stitchFrameSecret()
	if secret == "" {
		return false
	}
	thumbnailID, assetID = strings.TrimSpace(thumbnailID), strings.TrimSpace(assetID)
	if thumbnailID == "" || assetID == "" || strings.ContainsAny(thumbnailID+assetID, "\r\n/?#&") {
		return false
	}
	exp, err := strconv.ParseInt(strings.TrimSpace(expText), 10, 64)
	if err != nil {
		return false
	}
	expAt := time.Unix(exp, 0)
	if !expAt.After(now) || expAt.After(now.Add(stitchFrameURLTTL)) {
		return false
	}
	want, err := hex.DecodeString(thumbnailAssetMAC(secret, thumbnailRenderPath(thumbnailID, assetID), exp))
	got, err2 := hex.DecodeString(strings.TrimSpace(signature))
	return err == nil && err2 == nil && len(want) > 0 && len(want) == len(got) && hmac.Equal(want, got)
}

func thumbnailRenderPath(thumbnailID, assetID string) string {
	return "/stitch/thumbnails/" + thumbnailID + "/renders/" + assetID + ".jpg"
}

func thumbnailAssetMAC(secret, path string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("GET\n" + path + "\n" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignFrameURL returns a one-hour capability for one JPEG source still.
// The signature binds the video, timestamp, and width. It does not make the route public.
func SignFrameURL(videoID string, at float64, width int, now time.Time) (string, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" || strings.ContainsAny(videoID, "\r\n/?#&") || !finiteFrameTime(at) || width < 1 || width > 1920 {
		return "", fmt.Errorf("invalid frame identity")
	}
	secret := stitchFrameSecret()
	if secret == "" {
		return "", fmt.Errorf("thumbnail media signing secret is unavailable")
	}
	exp := now.Add(stitchFrameURLTTL).Unix()
	path := frameStillPath(videoID)
	t := formatFrameTime(at)
	q := url.Values{}
	q.Set("t", t)
	q.Set("w", strconv.Itoa(width))
	q.Set("fmt", "jpg")
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", frameStillMAC(secret, path, t, width, exp))
	return path + "?" + q.Encode(), nil
}

// ValidFrameSignature reports whether sig authorizes one JPEG still at now.
// Expired signatures and signatures dated more than an hour ahead fail.
func ValidFrameSignature(videoID, tText, widthText, fmtText, expText, signature string, now time.Time) bool {
	secret := stitchFrameSecret()
	if secret == "" {
		return false
	}
	videoID = strings.TrimSpace(videoID)
	if videoID == "" || strings.ContainsAny(videoID, "\r\n/?#&") {
		return false
	}
	at, err := strconv.ParseFloat(strings.TrimSpace(tText), 64)
	if err != nil || !finiteFrameTime(at) {
		return false
	}
	width, err := strconv.Atoi(strings.TrimSpace(widthText))
	if err != nil || width < 1 || width > 1920 {
		return false
	}
	if canonicalFrameFormat(fmtText) != "jpg" {
		return false
	}
	exp, ok := thumbnailCapabilityExpiry(expText, now)
	if !ok {
		return false
	}
	want, err := hex.DecodeString(frameStillMAC(secret, frameStillPath(videoID), formatFrameTime(at), width, exp))
	got, err2 := hex.DecodeString(strings.TrimSpace(signature))
	return err == nil && err2 == nil && len(want) > 0 && len(want) == len(got) && hmac.Equal(want, got)
}

// SignThumbnailPreviewURL returns a one-hour capability for one thumbnail preview.
// size, width, and rev are bound even when the URL omits an empty value.
// A signed preview is the canonical JPEG. The browser scales a sized editor link.
func SignThumbnailPreviewURL(thumbnailID, size string, width, rev int, now time.Time) (string, error) {
	thumbnailID = strings.TrimSpace(thumbnailID)
	size = strings.TrimSpace(size)
	if thumbnailID == "" || strings.ContainsAny(thumbnailID+size, "\r\n/?#&") || width < 0 || width > 1920 || rev < 0 {
		return "", fmt.Errorf("invalid thumbnail preview identity")
	}
	secret := stitchFrameSecret()
	if secret == "" {
		return "", fmt.Errorf("thumbnail media signing secret is unavailable")
	}
	exp := now.Add(stitchFrameURLTTL).Unix()
	path := thumbnailPreviewPath(thumbnailID)
	q := url.Values{}
	if size != "" {
		q.Set("size", size)
	}
	if width > 0 {
		q.Set("w", strconv.Itoa(width))
	}
	if rev > 0 {
		q.Set("rev", strconv.Itoa(rev))
	}
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", thumbnailPreviewMAC(secret, path, size, width, rev, exp))
	return path + "?" + q.Encode(), nil
}

// ValidThumbnailPreviewSignature reports whether sig authorizes one preview at now.
// Expired signatures and signatures dated more than an hour ahead fail.
func ValidThumbnailPreviewSignature(thumbnailID, size, widthText, revText, expText, signature string, now time.Time) bool {
	secret := stitchFrameSecret()
	if secret == "" {
		return false
	}
	thumbnailID = strings.TrimSpace(thumbnailID)
	size = strings.TrimSpace(size)
	if thumbnailID == "" || strings.ContainsAny(thumbnailID+size, "\r\n/?#&") {
		return false
	}
	width, rev, ok := canonicalPreviewExtents(widthText, revText)
	if !ok {
		return false
	}
	exp, ok := thumbnailCapabilityExpiry(expText, now)
	if !ok {
		return false
	}
	want, err := hex.DecodeString(thumbnailPreviewMAC(secret, thumbnailPreviewPath(thumbnailID), size, width, rev, exp))
	got, err2 := hex.DecodeString(strings.TrimSpace(signature))
	return err == nil && err2 == nil && len(want) > 0 && len(want) == len(got) && hmac.Equal(want, got)
}

func frameStillPath(videoID string) string {
	return "/frames/" + videoID
}

func thumbnailPreviewPath(thumbnailID string) string {
	return "/stitch/thumbnails/" + thumbnailID + "/preview.jpg"
}

func frameStillMAC(secret, path, t string, width int, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("GET\n" + path + "\nt=" + t + "\nw=" + strconv.Itoa(width) + "\nfmt=jpg\n" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func thumbnailPreviewMAC(secret, path, size string, width, rev int, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("GET\n" + path + "\nsize=" + size + "\nw=" + strconv.Itoa(width) + "\nrev=" + strconv.Itoa(rev) + "\n" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func formatFrameTime(at float64) string {
	return strconv.FormatFloat(at, 'f', 3, 64)
}

func finiteFrameTime(at float64) bool {
	return !math.IsNaN(at) && !math.IsInf(at, 0) && at >= 0
}

func canonicalFrameFormat(fmtText string) string {
	fmtText = strings.ToLower(strings.TrimSpace(fmtText))
	if fmtText == "" {
		return "jpg"
	}
	return fmtText
}

func canonicalPreviewExtents(widthText, revText string) (int, int, bool) {
	width := 0
	if strings.TrimSpace(widthText) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(widthText))
		if err != nil || n < 1 || n > 1920 {
			return 0, 0, false
		}
		width = n
	}
	rev := 0
	if strings.TrimSpace(revText) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(revText))
		if err != nil || n < 1 {
			return 0, 0, false
		}
		rev = n
	}
	return width, rev, true
}

func thumbnailCapabilityExpiry(expText string, now time.Time) (int64, bool) {
	exp, err := strconv.ParseInt(strings.TrimSpace(expText), 10, 64)
	if err != nil {
		return 0, false
	}
	expAt := time.Unix(exp, 0)
	if !expAt.After(now) || expAt.After(now.Add(stitchFrameURLTTL)) {
		return 0, false
	}
	return exp, true
}
