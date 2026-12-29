-- +goose Up
ALTER TABLE wiki_pages DROP CONSTRAINT wiki_pages_tree_check;
ALTER TABLE wiki_pages ADD CONSTRAINT wiki_pages_tree_check CHECK(tree IN ('creator','channel','clipping','topic','docs'));

-- +goose Down
-- Refuse rollback while docs exist; never discard wiki content.
ALTER TABLE wiki_pages DROP CONSTRAINT wiki_pages_tree_check;
ALTER TABLE wiki_pages ADD CONSTRAINT wiki_pages_tree_check CHECK(tree IN ('creator','channel','clipping','topic'));
