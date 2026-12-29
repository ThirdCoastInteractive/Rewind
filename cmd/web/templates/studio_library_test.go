package templates

import "testing"

func TestStudioPaginationPreservesSharedScope(t *testing.T) {
    got:=studioPageURL(StudioLibraryView{Path:"/clips",Scope:"all"},2)
    if got!="/clips?page=2&scope=all" { t.Fatalf("shared pagination=%s",got) }
    got=studioPageURL(StudioLibraryView{Path:"/exports"},2)
    if got!="/exports?page=2" { t.Fatalf("exports pagination=%s",got) }
}
