-- The debug store (atlas/rfc/0021): what running services sent over OTLP/HTTP and the Go
-- panics they reported, kept for debug.retention_days from received_us. Times are
-- microseconds since the Unix epoch. Attributes and events are JSON text, as sent.

-- +goose Up
CREATE TABLE debug_spans (
    trace_id       VARCHAR NOT NULL,  -- hex
    span_id        VARCHAR NOT NULL,  -- hex
    parent_span_id VARCHAR NOT NULL,  -- hex; '' for a root span
    service        VARCHAR NOT NULL,  -- service.name
    version        VARCHAR NOT NULL,  -- service.version, or the revision when there is none
    name           VARCHAR NOT NULL,
    kind           VARCHAR NOT NULL,  -- server, client, internal, producer, consumer or ''
    start_us       BIGINT  NOT NULL,
    end_us         BIGINT  NOT NULL,
    error          BOOLEAN NOT NULL,  -- status ERROR
    status_message VARCHAR NOT NULL,
    error_text     VARCHAR NOT NULL,  -- the status message, else the first exception.message
    attributes     VARCHAR NOT NULL,  -- JSON [[key, value], ...]
    events         VARCHAR NOT NULL,  -- JSON [{name, time_us, attributes}, ...]
    code_file      VARCHAR NOT NULL,  -- code.filepath (code.file.path) as sent
    code_line      INTEGER NOT NULL,
    code_function  VARCHAR NOT NULL,
    received_us    BIGINT  NOT NULL
);

CREATE TABLE debug_logs (
    time_us         BIGINT  NOT NULL,
    service         VARCHAR NOT NULL,
    version         VARCHAR NOT NULL,
    severity        VARCHAR NOT NULL,  -- TRACE, DEBUG, INFO, WARN, ERROR, FATAL or ''
    severity_number INTEGER NOT NULL,  -- OTLP's 1 to 24; 0 unset
    body            VARCHAR NOT NULL,
    trace_id        VARCHAR NOT NULL,
    span_id         VARCHAR NOT NULL,
    attributes      VARCHAR NOT NULL,
    code_file       VARCHAR NOT NULL,
    code_line       INTEGER NOT NULL,
    code_function   VARCHAR NOT NULL,
    received_us     BIGINT  NOT NULL
);

-- One build of a service, and the commit and repository of the lake it maps to.
CREATE TABLE debug_builds (
    service     VARCHAR NOT NULL,
    version     VARCHAR NOT NULL,
    revisions   VARCHAR NOT NULL,  -- JSON: the revisions to try, in order
    modified    BOOLEAN NOT NULL,  -- vcs.modified
    repository  VARCHAR NOT NULL,  -- '' until it maps
    commit_id   VARCHAR NOT NULL,
    tried_us    BIGINT  NOT NULL,  -- the last time ahto tried to map it; 0 never
    first_us    BIGINT  NOT NULL,
    last_us     BIGINT  NOT NULL,
    PRIMARY KEY (service, version)
);

-- One crash group: a crashing stack in one build.
CREATE TABLE debug_crashes (
    id         VARCHAR PRIMARY KEY,
    service    VARCHAR NOT NULL,
    version    VARCHAR NOT NULL,
    panic      VARCHAR NOT NULL,
    source     VARCHAR NOT NULL CHECK (source IN ('report', 'otel')),
    count      INTEGER NOT NULL,
    first_us   BIGINT  NOT NULL,
    last_us    BIGINT  NOT NULL,
    raw        VARCHAR NOT NULL,  -- the text of the last crash, cut at 64 KiB
    trace_id   VARCHAR NOT NULL   -- the trace of the last crash, when it came from a span
);

-- +goose Down
DROP TABLE debug_crashes;
DROP TABLE debug_builds;
DROP TABLE debug_logs;
DROP TABLE debug_spans;
