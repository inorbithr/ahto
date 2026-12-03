-- The probe sites of a build (atlas/prd/0005): which lines the build's probe rewriter put a
-- site on, so a probe on any other line is refused and the code view can show the
-- probeable lines. One row per file of a build; `sites` is a JSON list of
-- {line, func, vars}. A build sends its table once, when it is made.

-- +goose Up
CREATE TABLE debug_sites (
    service     VARCHAR NOT NULL,  -- service.name of the build
    version     VARCHAR NOT NULL,  -- service.version of the build
    file        VARCHAR NOT NULL,  -- module path plus the file's path in the module
    n           INTEGER NOT NULL,  -- how many sites the file has
    sites       VARCHAR NOT NULL,
    received_us BIGINT  NOT NULL,
    PRIMARY KEY (service, version, file)
);

-- +goose Down
DROP TABLE debug_sites;
