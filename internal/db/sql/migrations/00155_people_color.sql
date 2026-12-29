-- +goose Up
-- people.color is a lowercase #rrggbb swatch. NULL means unassigned.
-- The partial unique index lets many people stay uncolored.

ALTER TABLE people ADD COLUMN color text NULL;

ALTER TABLE people ADD CONSTRAINT people_color_hex
    CHECK (color IS NULL OR color ~ '^#[0-9a-f]{6}$');

CREATE UNIQUE INDEX people_color_uidx ON people (color) WHERE color IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION people_color_for_index(n integer) RETURNS text
LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    hue numeric;
    sat numeric := 0.72;
    val numeric := 0.92;
    chroma numeric;
    x numeric;
    m numeric;
    sector integer;
    rp numeric;
    gp numeric;
    bp numeric;
    rr integer;
    gg integer;
    bb integer;
BEGIN
    -- Golden-angle hue. 137.508 degrees keeps neighboring indices apart.
    -- PostgreSQL 16, tables 9.4 and 9.5: % and mod() exist only for
    -- smallint, integer, bigint, and numeric. Not for double precision.
    hue := mod(n::numeric * 137.508, 360);
    IF hue < 0 THEN
        hue := hue + 360;
    END IF;
    IF hue >= 360 THEN
        hue := 0;
    END IF;
    chroma := val * sat;
    x := chroma * (1 - abs(mod(hue / 60, 2) - 1));
    m := val - chroma;
    sector := floor(hue / 60)::integer;
    IF sector < 0 THEN
        sector := 0;
    ELSIF sector > 5 THEN
        sector := 0;
    END IF;
    CASE sector
        WHEN 0 THEN rp := chroma; gp := x;      bp := 0;
        WHEN 1 THEN rp := x;      gp := chroma; bp := 0;
        WHEN 2 THEN rp := 0;      gp := chroma; bp := x;
        WHEN 3 THEN rp := 0;      gp := x;      bp := chroma;
        WHEN 4 THEN rp := x;      gp := 0;      bp := chroma;
        ELSE        rp := chroma; gp := 0;      bp := x;
    END CASE;
    -- numeric round is half away from zero, matching Go math.Round.
    rr := round(((rp + m) * 255.0)::numeric)::integer;
    gg := round(((gp + m) * 255.0)::numeric)::integer;
    bb := round(((bp + m) * 255.0)::numeric)::integer;
    IF rr < 0 THEN rr := 0; ELSIF rr > 255 THEN rr := 255; END IF;
    IF gg < 0 THEN gg := 0; ELSIF gg > 255 THEN gg := 255; END IF;
    IF bb < 0 THEN bb := 0; ELSIF bb > 255 THEN bb := 255; END IF;
    RETURN '#'
        || lpad(to_hex(rr), 2, '0')
        || lpad(to_hex(gg), 2, '0')
        || lpad(to_hex(bb), 2, '0');
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE
    rec record;
    n integer := 0;
    chosen text;
    skips integer := 0;
BEGIN
    FOR rec IN SELECT id FROM people ORDER BY created_at, id LOOP
        LOOP
            chosen := people_color_for_index(n);
            n := n + 1;
            EXIT WHEN NOT EXISTS (SELECT 1 FROM people WHERE color = chosen);
            skips := skips + 1;
            IF skips > 100000 THEN
                RAISE EXCEPTION 'could not assign a distinct person color';
            END IF;
        END LOOP;
        UPDATE people SET color = chosen WHERE id = rec.id;
    END LOOP;
END $$;
-- +goose StatementEnd

DROP FUNCTION people_color_for_index(integer);

-- +goose Down
DROP INDEX IF EXISTS people_color_uidx;
ALTER TABLE people DROP COLUMN IF EXISTS color;
