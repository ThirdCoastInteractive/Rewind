package content

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"
	"thirdcoast.systems/rewind/pkg/plugin"
	"thirdcoast.systems/rewind/pkg/plugin/builtin"
)

func TestPersonMutationAllowsLocalUnlinkedPeople(t *testing.T) {
	previous := plugin.Current()
	plugin.Use(plugin.Set{Authz: builtin.LocalAuthz{}})
	t.Cleanup(func() { plugin.Use(previous) })
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/people/fixture/color", nil), httptest.NewRecorder())
	if err := authorizePersonMutation(c, nil, pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
}
