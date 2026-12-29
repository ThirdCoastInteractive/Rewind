package templates

import (
 "bytes"
 "context"
 "strings"
 "testing"
 "thirdcoast.systems/rewind/cmd/web/ctxkeys"
)

func TestWorkspaceSectionRejectsUnknownValues(t *testing.T) {
 ctx:=context.WithValue(context.Background(),ctxkeys.UISection,"unknown")
 if got:=workspaceSection(ctx,"account","account","connections");got!="account" {t.Fatal(got)}
 ctx=context.WithValue(ctx,ctxkeys.UISection,"connections")
 if got:=workspaceSection(ctx,"account","account","connections");got!="connections" {t.Fatal(got)}
}

func TestAccountPanelsArePeersAndFeedbackVisible(t *testing.T) {
 ctx:=context.WithValue(context.Background(),ctxkeys.UISection,"connections")
 var out bytes.Buffer
 if err:=SettingsContent("","Token created","",nil,"fixture",nil,"").Render(ctx,&out);err!=nil {t.Fatal(err)}
 html:=out.String()
 if strings.Count(html,`role="tabpanel"`)!=5 {t.Fatalf("expected five separate panels")}
 if strings.Count(html,"Token created")!=1 {t.Fatalf("feedback must appear once")}
 if !strings.Contains(html,`data-section-selected="connections"`) {t.Fatal("URL section was not rendered")}
 if !strings.Contains(html,`action="/settings/cookies?section=connections"`) {t.Fatal("cookie feedback loses selected section")}
}

func TestFeedbackSelectsPanelForLegacyRedirects(t *testing.T) {
 for message,want:=range map[string]string{"Username updated":"account","Could not revoke token":"connections","Preferences saved":"interface"} {
  var out bytes.Buffer
  if err:=SettingsContent("",message,"",nil,"fixture",nil,"").Render(context.Background(),&out);err!=nil {t.Fatal(err)}
  if !strings.Contains(out.String(),`data-section-selected="`+want+`"`){t.Errorf("%s must select %s",message,want)}
 }
}
