-- +goose Up
-- Titles from feeds were stored already escaped, then escaped again on
-- the page. Decode the stored entity so templates escape once.
UPDATE videos
SET title = replace(title, '&amp;amp;', '&amp;')
WHERE title LIKE '%&amp;amp;%';

UPDATE videos
SET title = replace(title, '&amp;', '&')
WHERE title LIKE '%&amp;%';

-- +goose Down
-- The original entity spelling is not recoverable.
