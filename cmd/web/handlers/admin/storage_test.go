package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/cmd/web/auth"
)

func TestAdminStoragePageRejectsNonAdminSession(t *testing.T) {
	sm := auth.NewSessionManager("storage-test-secret")
	for _, tc := range []struct {
		name  string
		level auth.AccessLevel
		want  int
	}{
		{name: "user", level: auth.AccessUser, want: http.StatusForbidden},
		{name: "admin", level: auth.AccessAdmin, want: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			login := httptest.NewRequest(http.MethodGet, "/admin/storage", nil)
			cookieResponse := httptest.NewRecorder()
			if err := sm.SaveSession(cookieResponse, login, "11111111-1111-1111-1111-111111111111", "fixture", tc.level); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/admin/storage", nil)
			request.Header.Set("Datastar-Request", "true")
			request.AddCookie(cookieResponse.Result().Cookies()[0])
			recorder := httptest.NewRecorder()
			e := echo.New()
			ctx := e.NewContext(request, recorder)
			err := HandleAdminStoragePage(sm, nil)(ctx)
			if tc.level == auth.AccessUser {
				if err == nil {
					t.Fatal("non-admin request continued past authorization")
				}
				he, ok := err.(*echo.HTTPError)
				if !ok || he.Code != tc.want {
					t.Fatalf("authorization error=%v, want HTTP %d", err, tc.want)
				}
				e.HTTPErrorHandler(err, ctx)
			} else if err != nil {
				t.Fatal(err)
			}
			if recorder.Code != tc.want {
				t.Fatalf("status=%d, want %d", recorder.Code, tc.want)
			}
		})
	}
}

func TestAdminStoragePageRendersScannerWithoutInventory(t *testing.T) {
	sm := auth.NewSessionManager("storage-test-secret")
	request := httptest.NewRequest(http.MethodGet, "/admin/storage", nil)
	login := httptest.NewRecorder()
	if err := sm.SaveSession(login, request, "11111111-1111-1111-1111-111111111111", "fixture", auth.AccessAdmin); err != nil {
		t.Fatal(err)
	}
	request.AddCookie(login.Result().Cookies()[0])
	response := httptest.NewRecorder()
	if err := HandleAdminStoragePage(sm, nil)(echo.New().NewContext(request, response)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Scan archive", "Loading recordings", "/admin/storage?inventory=1"} {
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
			t.Fatalf("status %d, missing %q in Storage page", response.Code, want)
		}
	}
}

func TestAdminStorageMutationRejectsNonAdminBeforeDatabase(t *testing.T) {
	sm := auth.NewSessionManager("storage-test-secret")
	login := httptest.NewRequest(http.MethodPost, "/admin/storage/channels/11111111-1111-1111-1111-111111111111/protect", nil)
	cookieResponse := httptest.NewRecorder()
	if err := sm.SaveSession(cookieResponse, login, "11111111-1111-1111-1111-111111111111", "fixture", auth.AccessUser); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/admin/storage/channels/11111111-1111-1111-1111-111111111111/protect", nil)
	request.AddCookie(cookieResponse.Result().Cookies()[0])
	recorder := httptest.NewRecorder()
	e := echo.New()
	ctx := e.NewContext(request, recorder)
	ctx.SetParamNames("id")
	ctx.SetParamValues("11111111-1111-1111-1111-111111111111")
	err := HandleAdminStorageProtect(sm, nil)(ctx)
	if httpErr, ok := err.(*echo.HTTPError); !ok || httpErr.Code != http.StatusForbidden {
		t.Fatalf("non-admin mutation error=%v, want HTTP %d before database access", err, http.StatusForbidden)
	}
	e.HTTPErrorHandler(err, ctx)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status=%d, want %d", recorder.Code, http.StatusForbidden)
	}
}
