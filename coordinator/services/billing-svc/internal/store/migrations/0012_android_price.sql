-- +goose Up
-- +goose StatementBegin
-- A started minute of a build for Android costs what one for the iPhone costs (docs/adr/0007).
INSERT INTO price (item, currency, amount) VALUES ('android_build_minute', 'GRID', 500000000)
    ON CONFLICT (item) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM price WHERE item = 'android_build_minute';
-- +goose StatementEnd
