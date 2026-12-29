//go:build integration

package integration

import (
	"sync"
	"testing"

	"github.com/google/uuid"
	"thirdcoast.systems/rewind/internal/people"
)

func TestConcurrentPersonAliasAddsPreserveBothAliases(t *testing.T) {
	dbc, ctx := creatorTestDB(t)
	personID := uuid.NewString()
	if _, err := dbc.Pool.Exec(ctx, `INSERT INTO people(id,name,aliases) VALUES($1,'Alias Lock Fixture','{}')`, personID); err != nil {
		t.Fatal(err)
	}
	store := people.NewStore(dbc)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	for _, alias := range []string{"First Alias", "Second Alias"} {
		wg.Add(1)
		go func(alias string) {
			defer wg.Done()
			<-start
			_, err := store.AddAlias(ctx, personID, alias, false, false)
			errCh <- err
		}(alias)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.Get(ctx, personID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Aliases) != 2 || got.Aliases[0].Name != "First Alias" || got.Aliases[1].Name != "Second Alias" {
		t.Fatalf("concurrent updates lost an alias: %#v", got.Aliases)
	}
}
