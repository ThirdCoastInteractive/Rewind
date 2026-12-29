package stitch_api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
	"thirdcoast.systems/rewind/cmd/web/handlers/common"
	rewindmcp "thirdcoast.systems/rewind/internal/mcp"
)

const frameAuthJobID = "11111111-1111-4111-8111-111111111111"

func TestStitchFrameSignatureCheck(t *testing.T) {
	t.Setenv("SESSION_SECRET", "test-frame-secret")
	now := time.Unix(1_700_000_000, 0)
	validExp := now.Add(time.Hour).Unix()
	validSig, err := rewindmcp.StitchFrameMAC(frameAuthJobID, validExp)
	if err != nil {
		t.Fatal(err)
	}
	if !rewindmcp.ValidStitchFrameSignature(frameAuthJobID, strconv.FormatInt(validExp, 10), validSig, now) {
		t.Fatal("valid signature rejected")
	}
	expiredExp := now.Add(-time.Second).Unix()
	expiredSig, err := rewindmcp.StitchFrameMAC(frameAuthJobID, expiredExp)
	if err != nil {
		t.Fatal(err)
	}
	if rewindmcp.ValidStitchFrameSignature(frameAuthJobID, strconv.FormatInt(expiredExp, 10), expiredSig, now) {
		t.Fatal("expired signature accepted")
	}
	longExp := now.Add(time.Hour + time.Second).Unix()
	longSig, err := rewindmcp.StitchFrameMAC(frameAuthJobID, longExp)
	if err != nil {
		t.Fatal(err)
	}
	if rewindmcp.ValidStitchFrameSignature(frameAuthJobID, strconv.FormatInt(longExp, 10), longSig, now) {
		t.Fatal("signature longer than one hour accepted")
	}
	otherSig, err := rewindmcp.StitchFrameMAC("22222222-2222-4222-8222-222222222222", validExp)
	if err != nil {
		t.Fatal(err)
	}
	if rewindmcp.ValidStitchFrameSignature(frameAuthJobID, strconv.FormatInt(validExp, 10), otherSig, now) {
		t.Fatal("signature for another job accepted")
	}
	tampered := strings.Repeat("0", len(validSig))
	if rewindmcp.ValidStitchFrameSignature(frameAuthJobID, strconv.FormatInt(validExp, 10), tampered, now) {
		t.Fatal("tampered signature accepted")
	}

	signedURL, err := rewindmcp.SignStitchFrameURL(frameAuthJobID, now)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, signedURL, nil)
	if _, err := req.Cookie(auth.SessionName); err == nil {
		t.Fatal("signature request carried a session cookie")
	}
	c, _ := frameAuthContext(req)
	sm := auth.NewSessionManager("test-frame-secret")
	if _, _, err := common.RequireSessionUser(c, sm); err == nil {
		t.Fatal("cookie session was present")
	}
	grant, ok := stitchStreamGrantFrom(c, sm, nil, frameAuthJobID, now)
	if !ok || !grant.signed {
		t.Fatal("valid signature required a cookie")
	}

	handlerExpired := time.Now().Add(-time.Minute).Unix()
	handlerExpiredSig, err := rewindmcp.StitchFrameMAC(frameAuthJobID, handlerExpired)
	if err != nil {
		t.Fatal(err)
	}
	handlerLong := time.Now().Add(2 * time.Hour).Unix()
	handlerLongSig, err := rewindmcp.StitchFrameMAC(frameAuthJobID, handlerLong)
	if err != nil {
		t.Fatal(err)
	}
	if rec := callFrameStream(t, "/api/stitch/"+frameAuthJobID+"/stream?exp="+strconv.FormatInt(handlerExpired, 10)+"&sig="+handlerExpiredSig); rec.Code != 401 {
		t.Fatalf("expired status %d", rec.Code)
	}
	if rec := callFrameStream(t, "/api/stitch/"+frameAuthJobID+"/stream"); rec.Code != 401 {
		t.Fatalf("anonymous status %d", rec.Code)
	}
	if rec := callFrameStream(t, "/api/stitch/"+frameAuthJobID+"/stream?exp="+strconv.FormatInt(handlerLong, 10)+"&sig="+handlerLongSig); rec.Code != 401 {
		t.Fatalf("over-long status %d", rec.Code)
	}
	freshURL, err := rewindmcp.SignStitchFrameURL(frameAuthJobID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fresh := callFrameStream(t, freshURL)
	if fresh.Code == 401 {
		t.Fatal("valid signature was unauthorized without a cookie")
	}
	if fresh.Code != 500 {
		t.Fatalf("valid signature status %d, want database failure after auth", fresh.Code)
	}

	previewURL, err := rewindmcp.SignStitchAssetURL(frameAuthJobID, "preview", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	parsedPreview, err := url.Parse(previewURL)
	if err != nil {
		t.Fatal(err)
	}
	if !rewindmcp.ValidStitchAssetSignature(frameAuthJobID, "preview", parsedPreview.Query().Get("exp"), parsedPreview.Query().Get("sig"), time.Now()) {
		t.Fatal("valid preview signature rejected")
	}
	if rewindmcp.ValidStitchFrameSignature(frameAuthJobID, parsedPreview.Query().Get("exp"), parsedPreview.Query().Get("sig"), time.Now()) {
		t.Fatal("preview signature authorized a frame")
	}
	preview := callFrameStream(t, previewURL)
	if preview.Code != 500 {
		t.Fatalf("valid preview signature status %d, want database failure after auth", preview.Code)
	}

	// The pre-kind frame URL signature remains valid as a frame-only capability.
	legacyExp := time.Now().Add(time.Hour).Unix()
	legacySig, err := rewindmcp.StitchFrameMAC(frameAuthJobID, legacyExp)
	if err != nil {
		t.Fatal(err)
	}
	legacy := callFrameStream(t, "/api/stitch/"+frameAuthJobID+"/stream?exp="+strconv.FormatInt(legacyExp, 10)+"&sig="+legacySig)
	if legacy.Code != 500 {
		t.Fatalf("legacy frame URL status %d, want database failure after auth", legacy.Code)
	}
	previewScopeTamper := strings.Replace(previewURL, "kind=preview", "kind=frame", 1)
	if rec := callFrameStream(t, previewScopeTamper); rec.Code != 401 {
		t.Fatalf("preview signature accepted as frame: status %d", rec.Code)
	}
}

func TestStitchFrameStillRejectsVideo(t *testing.T) {
	if stitchFrameStill("export", "/data/a.mp4") || stitchFrameStill("frame", "/data/a.mp4") || stitchFrameStill("preview", "/data/a.png") {
		t.Fatal("video would be served by the frame bypass")
	}
	if !stitchFrameStill("frame", "/data/a.PNG") {
		t.Fatal("png frame rejected")
	}
	if hasPNGMagic(bytes.NewReader(append([]byte("\x00\x00\x00\x18ftyp"), make([]byte, 8)...))) {
		t.Fatal("mp4 looked like a png")
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("rest")...)
	if !hasPNGMagic(bytes.NewReader(png)) {
		t.Fatal("png rejected")
	}
}

func frameAuthContext(req *http.Request) (echo.Context, *httptest.ResponseRecorder) {
	e := echo.New()
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("id")
	c.SetParamValues(frameAuthJobID)
	return c, rec
}

func callFrameStream(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	c, rec := frameAuthContext(req)
	sm := auth.NewSessionManager("test-frame-secret")
	if err := HandleStitchStream(sm, nil)(c); err != nil {
		t.Fatal(err)
	}
	return rec
}
