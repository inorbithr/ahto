// The security reads (study 0073, follow-up 2026-12-14): split from source.ts so the generated security protobuf
// (security_pb.ts, 91 KB) loads with the security pages, the Overview and Home, not with the entry.
import { call, parse } from "./api.ts";
import type { JsonValue } from "@bufbuild/protobuf";
import {
  GetAdvisoryResponseSchema,
  GetPostureResponseSchema,
  GetSourcesResponseSchema,
  ListDependenciesResponseSchema,
  ListFindingsResponseSchema,
  SearchAdvisoriesResponseSchema,
  type GetAdvisoryResponse,
  type GetPostureResponse,
  type GetSourcesResponse,
  type ListDependenciesResponse,
  type ListFindingsResponse,
  type SearchAdvisoriesResponse,
} from "./gen/ahto/security/v1/security_pb.ts";
import { address } from "./source.ts";

// ahto's SecurityService (proto/ahto/security/v1, RFC 0009): the advisory feeds kept in the lake (OSV, CISA KEV,
// EPSS) and the search over them. Never kept: every sync moves them. Read-only; the page never syncs.
export type { Advisory, Facet, GetAdvisoryResponse, GetSourcesResponse, SearchAdvisoriesResponse, Source as AdvisorySource } from "./gen/ahto/security/v1/security_pb.ts";

/** A SearchAdvisories question; empty fields are left out. `severityMin` and `order` are the enum names'
 *  tails ("high", "epss"). */
export type AdvisoryQuery = {
  query?: string;
  ecosystem?: string;
  package?: string;
  severityMin?: string;
  kevOnly?: boolean;
  epssMin?: number;
  order?: string;
  pageSize?: number;
  pageToken?: string;
};

export const getSources = async (signal?: AbortSignal): Promise<GetSourcesResponse> =>
  parse(GetSourcesResponseSchema, await call<JsonValue>(address("sources", {}, "security"), { signal }));

export const advisoriesAddress = (q: AdvisoryQuery) =>
  address(
    "advisories",
    {
      query: q.query?.trim(),
      ecosystem: q.ecosystem,
      package: q.package,
      severity_min: q.severityMin ? `SEVERITY_${q.severityMin.toUpperCase()}` : undefined,
      kev_only: q.kevOnly ? "true" : undefined,
      epss_min: q.epssMin ? q.epssMin : undefined,
      order: q.order ? `ORDER_${q.order.toUpperCase()}` : undefined,
      page_size: q.pageSize,
      page_token: q.pageToken,
    },
    "security",
  );

export const searchAdvisories = async (q: AdvisoryQuery, signal?: AbortSignal): Promise<SearchAdvisoriesResponse> =>
  parse(SearchAdvisoriesResponseSchema, await call<JsonValue>(advisoriesAddress(q), { signal }));

export const getAdvisory = async (id: string, signal?: AbortSignal): Promise<GetAdvisoryResponse> =>
  parse(GetAdvisoryResponseSchema, await call<JsonValue>(`/v1/security/advisories/${encodeURIComponent(id)}`, { signal }));

// A repository's own security (chunk 50): its grade, the findings (a flaw in a package version its manifests
// pin) and the dependencies, all read by ahto at one commit; an empty commit is the default branch head.
export type { Dependency, Exposure, Finding, GetPostureResponse, ListDependenciesResponse, ListFindingsResponse, Manifest } from "./gen/ahto/security/v1/security_pb.ts";

/** The repository and commit a posture question is about. */
export type RepoAt = { repo: string; commit?: string };

export const postureAddress = (q: RepoAt) => address("posture", { repo: q.repo, commit: q.commit }, "security");

export const getPosture = async (q: RepoAt, signal?: AbortSignal): Promise<GetPostureResponse> =>
  parse(GetPostureResponseSchema, await call<JsonValue>(postureAddress(q), { signal }));

/** A ListFindings question; empty fields are left out; `severityMin` and `order` are the enum names' tails. */
export type FindingQuery = RepoAt & {
  severityMin?: string;
  kevOnly?: boolean;
  fixableOnly?: boolean;
  directOnly?: boolean;
  /** List the findings the server set aside (in tests, examples, generator folders) instead of the product's. */
  aside?: boolean;
  /** With aside: only the findings set aside for this reason (Finding.aside); none is every reason. */
  asideReason?: string;
  ecosystem?: string;
  query?: string;
  /** Finding kinds to keep (vulnerable_dependency, secret, …); none keeps every kind. */
  kinds?: readonly string[];
  order?: string;
  pageSize?: number;
  pageToken?: string;
};

export const findingsAddress = (q: FindingQuery) =>
  address(
    "findings",
    {
      repo: q.repo,
      commit: q.commit,
      severity_min: q.severityMin ? `SEVERITY_${q.severityMin.toUpperCase()}` : undefined,
      kev_only: q.kevOnly ? "true" : undefined,
      fixable_only: q.fixableOnly ? "true" : undefined,
      direct_only: q.directOnly ? "true" : undefined,
      aside: q.aside ? "true" : undefined,
      aside_reason: q.aside && q.asideReason ? q.asideReason : undefined,
      ecosystem: q.ecosystem,
      query: q.query?.trim(),
      kinds: q.kinds?.length ? [...q.kinds] : undefined,
      order: q.order ? `FINDING_ORDER_${q.order.toUpperCase()}` : undefined,
      page_size: q.pageSize,
      page_token: q.pageToken,
    },
    "security",
  );

export const listFindings = async (q: FindingQuery, signal?: AbortSignal): Promise<ListFindingsResponse> =>
  parse(ListFindingsResponseSchema, await call<JsonValue>(findingsAddress(q), { signal }));

/** A ListDependencies question; empty fields are left out. */
export type DependencyQuery = RepoAt & {
  ecosystem?: string;
  query?: string;
  directOnly?: boolean;
  vulnerableOnly?: boolean;
  pageSize?: number;
  pageToken?: string;
};

export const dependenciesAddress = (q: DependencyQuery) =>
  address(
    "dependencies",
    {
      repo: q.repo,
      commit: q.commit,
      ecosystem: q.ecosystem,
      query: q.query?.trim(),
      direct_only: q.directOnly ? "true" : undefined,
      vulnerable_only: q.vulnerableOnly ? "true" : undefined,
      page_size: q.pageSize,
      page_token: q.pageToken,
    },
    "security",
  );

export const listDependencies = async (q: DependencyQuery, signal?: AbortSignal): Promise<ListDependenciesResponse> =>
  parse(ListDependenciesResponseSchema, await call<JsonValue>(dependenciesAddress(q), { signal }));
