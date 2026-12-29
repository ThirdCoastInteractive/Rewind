-- +goose Up
CREATE TABLE person_color_palette (
    position integer PRIMARY KEY,
    family text NOT NULL,
    color text NOT NULL UNIQUE CHECK (color ~ '^#[0-9a-f]{6}$')
);

-- Convert the OKLCH swatches to sRGB for existing #rrggbb consumers.
-- Keep only colors that fit the gamut. At each lightness use progressively
-- quieter variants, and spread adjacent assignments around the hue wheel.
WITH families(ordinal, name, hue, chroma) AS (
    VALUES (0,'Coral',25,0.145), (1,'Jade',155,0.131), (2,'Indigo',270,0.144),
           (3,'Amber',78,0.132), (4,'Rose',350,0.147), (5,'Teal',190,0.112),
           (6,'Orange',50,0.14), (7,'Blue',245,0.133), (8,'Lime',118,0.127),
           (9,'Violet',303,0.143), (10,'Cyan',218,0.107), (11,'Green',140,0.138)
), lightness(step, l) AS (
    VALUES (0,0.68), (1,0.59), (2,0.76), (3,0.64), (4,0.72), (5,0.55), (6,0.80), (7,0.83)
), intensity(step, scale) AS (
    VALUES (0,1.0), (1,0.85), (2,0.70), (3,0.57), (4,0.45), (5,0.34)
), lab AS (
    SELECT (lightness.step + 8 * intensity.step) * 12 + ordinal AS position, name,
        lightness.l AS l, chroma * scale * cos(radians(hue)) AS a, chroma * scale * sin(radians(hue)) AS b
    FROM families CROSS JOIN lightness CROSS JOIN intensity
), lms AS (
    SELECT position, name,
        power(l + 0.3963377774*a + 0.2158037573*b, 3) AS l,
        power(l - 0.1055613458*a - 0.0638541728*b, 3) AS m,
        power(l - 0.0894841775*a - 1.2914855480*b, 3) AS s
    FROM lab
), rgb AS (
    SELECT position, name,
        4.0767416621*l - 3.3077115913*m + 0.2309699292*s AS r,
       -1.2684380046*l + 2.6097574011*m - 0.3413193965*s AS g,
       -0.0041960863*l - 0.7034186147*m + 1.7076147010*s AS b
    FROM lms
), colors AS (
    SELECT position, name,
        '#' || lpad(to_hex(round(255 * (1.055 * power(greatest(r, 0), 1.0/2.4) - 0.055))::int), 2, '0')
            || lpad(to_hex(round(255 * (1.055 * power(greatest(g, 0), 1.0/2.4) - 0.055))::int), 2, '0')
            || lpad(to_hex(round(255 * (1.055 * power(greatest(b, 0), 1.0/2.4) - 0.055))::int), 2, '0') AS color
    FROM rgb WHERE r BETWEEN 0.0031308 AND 1 AND g BETWEEN 0.0031308 AND 1 AND b BETWEEN 0.0031308 AND 1
)
INSERT INTO person_color_palette(position, family, color)
SELECT DISTINCT ON (color) position, name, color FROM colors ORDER BY color, position;

CREATE TABLE person_color_backfill (
    person_id uuid PRIMARY KEY REFERENCES people(id) ON DELETE CASCADE,
    previous_color text,
    assigned_color text NOT NULL
);

-- The previous HSV generator fixed the lowest and highest RGB channels at
-- 0x42 and 0xeb. Preserve saved colors outside that signature and leave
-- anonymous face clusters alone.
WITH candidates AS (
    SELECT p.id, p.color, row_number() OVER (ORDER BY p.created_at, p.id) AS n
    FROM people p
    CROSS JOIN LATERAL (
        SELECT ARRAY[substr(p.color, 2, 2), substr(p.color, 4, 2), substr(p.color, 6, 2)] AS channels
    ) c
    WHERE btrim(p.name) <> '' AND NOT p.hidden AND p.merged_into IS NULL
      AND (p.color IS NULL OR ('42' = ANY(c.channels) AND 'eb' = ANY(c.channels)
           AND (SELECT bool_and(channel BETWEEN '42' AND 'eb') FROM unnest(c.channels) AS channel)))
), available AS (
    SELECT s.color, row_number() OVER (ORDER BY s.position) AS n
    FROM person_color_palette s WHERE NOT EXISTS (SELECT 1 FROM people p WHERE p.color = s.color)
)
INSERT INTO person_color_backfill(person_id, previous_color, assigned_color)
SELECT c.id, c.color, a.color FROM candidates c JOIN available a USING (n);

UPDATE people p SET color = b.assigned_color FROM person_color_backfill b WHERE p.id = b.person_id;

-- +goose StatementBegin
CREATE FUNCTION assign_person_palette_color() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.name IS NOT DISTINCT FROM OLD.name AND NEW.color IS NOT DISTINCT FROM OLD.color THEN
        RETURN NEW;
    END IF;
    IF NEW.color IS NULL AND (btrim(NEW.name) = '' OR NEW.hidden OR NEW.merged_into IS NOT NULL) THEN
        RETURN NEW;
    END IF;
    -- Reserve a free swatch across concurrent creates and custom color edits.
    PERFORM pg_advisory_xact_lock(hashtextextended('rewind:person-color', 0));
    IF NEW.color IS NULL THEN
        SELECT s.color INTO NEW.color FROM person_color_palette s
        WHERE NOT EXISTS (SELECT 1 FROM people p WHERE p.color = s.color)
        ORDER BY s.position LIMIT 1;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER people_assign_palette_color BEFORE INSERT OR UPDATE OF name, color ON people
    FOR EACH ROW EXECUTE FUNCTION assign_person_palette_color();

-- +goose Down
DROP TRIGGER people_assign_palette_color ON people;
DROP FUNCTION assign_person_palette_color();

UPDATE people p SET color = b.previous_color FROM person_color_backfill b
WHERE p.id = b.person_id AND p.color = b.assigned_color
  AND NOT EXISTS (SELECT 1 FROM people other WHERE other.color = b.previous_color AND other.id <> p.id);

DROP TABLE person_color_backfill;
DROP TABLE person_color_palette;
