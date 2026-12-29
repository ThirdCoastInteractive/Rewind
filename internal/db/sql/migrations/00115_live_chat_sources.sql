-- +goose Up
-- Chat search matches YouTube, Kick, and Twitch replay rows.
-- pg_get_functiondef returns the plpgsql source. Quotes inside those
-- string literals are doubled, so the predicate is matched in that form.
-- +goose StatementBegin
DO $chat$
DECLARE
  def text;
  old_pred text := 'c.source = ''''youtube.com/live_chat''''';
  new_pred text := 'c.source IN (''''youtube.com/live_chat'''', ''''kick.com/live_chat'''', ''''twitch.tv/live_chat'''')';
BEGIN
  def := pg_get_functiondef('analyzer_search(uuid[],integer[],text[],text[],boolean[],date,date,text[],text[])'::regprocedure);
  IF position('kick.com/live_chat' IN def) = 0 THEN
    IF position(old_pred IN def) = 0 THEN
      RAISE EXCEPTION 'analyzer_search chat source predicate was not found';
    END IF;
    def := replace(def, old_pred, new_pred);
  END IF;
  IF position('kick.com/live_chat' IN def) = 0 THEN
    RAISE EXCEPTION 'analyzer_search chat source was not rewritten';
  END IF;
  EXECUTE def;
END
$chat$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $chat$
DECLARE
  def text;
  new_pred text := 'c.source IN (''''youtube.com/live_chat'''', ''''kick.com/live_chat'''', ''''twitch.tv/live_chat'''')';
  old_pred text := 'c.source = ''''youtube.com/live_chat''''';
BEGIN
  def := pg_get_functiondef('analyzer_search(uuid[],integer[],text[],text[],boolean[],date,date,text[],text[])'::regprocedure);
  IF position(new_pred IN def) > 0 THEN
    def := replace(def, new_pred, old_pred);
  END IF;
  IF position(old_pred IN def) = 0 THEN
    RAISE EXCEPTION 'analyzer_search chat source was not restored';
  END IF;
  EXECUTE def;
END
$chat$;
-- +goose StatementEnd
