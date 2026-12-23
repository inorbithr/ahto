-- The commits the builds of a service and version said they were built from. Two builds can
-- share a service and a version, so there can be several. A record of the debug store may be
-- shown to a caller on another machine only when every one of them is in a repository that may
-- be shared (atlas/rfc/0062).

-- +goose Up
CREATE TABLE debug_build_commits (
    service   VARCHAR NOT NULL,  -- service.name of the build
    version   VARCHAR NOT NULL,  -- service.version of the build
    commit_id VARCHAR NOT NULL,  -- the commit, or '' for a sender that named none
    last_us   BIGINT  NOT NULL,  -- the last time it sent something, at most a minute old
    PRIMARY KEY (service, version, commit_id)
);

-- Which commits sent what is stored already is not known.
INSERT INTO debug_build_commits SELECT service, version, '', last_us FROM debug_builds;

-- The commit the site table of a file is of, '' when its sender named none.
ALTER TABLE debug_sites ADD COLUMN commit_id VARCHAR DEFAULT '';

-- +goose Down
ALTER TABLE debug_sites DROP COLUMN commit_id;
DROP TABLE debug_build_commits;
