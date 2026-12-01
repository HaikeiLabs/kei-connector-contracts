// The Snowflake SQL API v2 connection: an SQL connection that runs one
// statement over HTTP with a key-pair JWT. Mirrors
// gen/go/kei/connection/snowflake.go; fixtures/connection/snowflake.v1.json
// holds the parity cases every language replays. It takes a token
// function, never the private key (the harness mints the JWT), and no
// error carries the token or a response body.
import type { JsonValue } from '@bufbuild/protobuf';
import { mapError, newHTTP, type SQL } from './index.js';

export const DEFAULT_SNOWFLAKE_STATEMENT_TIMEOUT_SECONDS = 60;
export const DEFAULT_SNOWFLAKE_POLL_INTERVAL_MS = 500;

const STATEMENTS_PATH = '/api/v2/statements';
const OP_ID = 'snowflake';
const INTEGER = /^-?[0-9]+$/;
const DECIMAL = /^-?[0-9]+(\.[0-9]+)?$/;
const FLOAT = /^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$/;
const TRUE = new Set(['1', 't', 'T', 'TRUE', 'true', 'True']);
const FALSE = new Set(['0', 'f', 'F', 'FALSE', 'false', 'False']);
const NS = 1_000_000_000n;
const MAX_EXACT_INT = 9007199254740992;

/** The SQL API answered an envelope the connection cannot read: drift. The message names the column and the expected shape, never a value. */
export class SnowflakeDecodeError extends Error {
  constructor(readonly what: string) {
    super(`connection: snowflake: response does not match the contract (${what})`);
  }
}

export interface SnowflakeConfig {
  /** The account URL, https://<account>.snowflakecomputing.com. */
  baseURL: string;
  /** Returns a key-pair JWT; called once per HTTP request. */
  token: () => Promise<string>;
  role?: string;
  warehouse?: string;
  database?: string;
  schema?: string;
  statementTimeoutSeconds?: number;
  pollIntervalMs?: number;
}

interface RowType { name?: unknown; type?: unknown; precision?: unknown; scale?: unknown }
type Envelope = Record<string, any>;

/**
 * An SQL connection over the Snowflake SQL API v2. Cells keep their precision: a scale-0 FIXED value is a bigint
 * (a string beyond 2^53 in the response), a scaled FIXED its decimal string, BOOLEAN a boolean, REAL a number,
 * DATE and TIMESTAMP_* an RFC 3339 UTC string, and every other type its string.
 */
export function newSnowflakeSQL(cfg: SnowflakeConfig): SQL {
  if (!cfg.baseURL) throw new Error('connection: newSnowflakeSQL: empty base URL');
  if (typeof cfg.token !== 'function') throw new Error('connection: newSnowflakeSQL: token is required');
  newHTTP(cfg.baseURL, 'bearer', 'base-url-check'); // validates the base URL the same way
  const timeout = cfg.statementTimeoutSeconds && cfg.statementTimeoutSeconds > 0 ? Math.trunc(cfg.statementTimeoutSeconds) : DEFAULT_SNOWFLAKE_STATEMENT_TIMEOUT_SECONDS;
  const poll = cfg.pollIntervalMs && cfg.pollIntervalMs > 0 ? cfg.pollIntervalMs : DEFAULT_SNOWFLAKE_POLL_INTERVAL_MS;
  const context: Record<string, string> = {};
  for (const key of ['database', 'schema', 'warehouse', 'role'] as const) if (cfg[key]) context[key] = cfg[key] as string;
  const token = cfg.token;
  const baseURL = cfg.baseURL;

  async function call(method: string, path: string, query: URLSearchParams, body?: string): Promise<[number, Envelope]> {
    const jwt = await token();
    if (!jwt || /[\r\n\0]/.test(jwt)) throw new Error('connection: snowflake: token is empty or has a control character');
    const http = newHTTP(baseURL, 'bearer', jwt, undefined, { 'X-Snowflake-Authorization-Token-Type': 'KEYPAIR_JWT', 'User-Agent': 'kei-connector-contracts' });
    const resp = await http.do(method, path, query, body);
    const err = mapError(OP_ID, resp.status, []);
    if (err) throw err;
    let parsed: unknown;
    try { parsed = JSON.parse(resp.body); } catch { throw new SnowflakeDecodeError('result envelope is not JSON'); }
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) throw new SnowflakeDecodeError('result envelope is not an object');
    return [resp.status, parsed as Envelope];
  }

  const sql: SQL & { toJSON(): string; toString(): string } = {
    toJSON: () => 'connection.Snowflake{}',
    toString: () => 'connection.Snowflake{}',
    async query(statement: string, args: JsonValue[], maxRows: bigint) {
      if (maxRows <= 0n) throw new Error(`connection: query: maxRows must be positive, got ${maxRows}`);
      const bindings = toBindings(args);
      const body: Record<string, unknown> = { statement, timeout, parameters: { MULTI_STATEMENT_COUNT: '1' }, ...context };
      if (Object.keys(bindings).length) body.bindings = bindings;
      let [status, res] = await call('POST', STATEMENTS_PATH, new URLSearchParams(), JSON.stringify(body));
      while (status === 202) {
        const handle = res.statementHandle;
        if (typeof handle !== 'string' || !handle) throw new SnowflakeDecodeError('asynchronous statement without a handle');
        await new Promise(resolve => setTimeout(resolve, poll));
        [status, res] = await call('GET', `${STATEMENTS_PATH}/${encodeURIComponent(handle)}`, new URLSearchParams());
      }
      const meta = res.resultSetMetaData;
      const rowType: RowType[] | undefined = meta && typeof meta === 'object' ? meta.rowType : undefined;
      if (!Array.isArray(rowType) || rowType.length === 0 || !rowType.every(r => r && typeof r === 'object')) throw new SnowflakeDecodeError('result has no rowType');
      const columns = rowType.map(rt => ({ name: String(rt.name ?? ''), type: typeName(rt) }));
      const raw = data(res);
      const partitions: unknown[] = Array.isArray(meta.partitionInfo) ? meta.partitionInfo : [];
      for (let p = 1; p < partitions.length && BigInt(raw.length) <= maxRows; p++) {
        const handle = res.statementHandle;
        if (typeof handle !== 'string' || !handle) throw new SnowflakeDecodeError('partitioned result without a handle');
        const [, part] = await call('GET', `${STATEMENTS_PATH}/${encodeURIComponent(handle)}`, new URLSearchParams({ partition: String(p) }));
        raw.push(...data(part));
      }
      const truncated = BigInt(raw.length) > maxRows;
      const rows = raw.slice(0, Number(maxRows)).map((r, i) => toRow(r, rowType, i));
      return { columns, rows, truncated };
    },
  };
  return sql;
}

function data(res: Envelope): unknown[] {
  const d = res.data;
  if (d === undefined || d === null) return [];
  if (!Array.isArray(d)) throw new SnowflakeDecodeError('data is not a list');
  return [...d];
}

function gFormat(f: number): string {
  if (Number.isNaN(f)) return 'NaN';
  if (!Number.isFinite(f)) return f > 0 ? '+Inf' : '-Inf';
  return String(f);
}

function toBindings(args: JsonValue[]): Record<string, { type: string; value: string | null }> {
  const out: Record<string, { type: string; value: string | null }> = {};
  args.forEach((a, i) => {
    const key = String(i + 1);
    if (a === null) out[key] = { type: 'TEXT', value: null };
    else if (typeof a === 'boolean') out[key] = { type: 'BOOLEAN', value: a ? 'true' : 'false' };
    else if (typeof a === 'string') out[key] = { type: 'TEXT', value: a };
    else if (typeof a === 'number') {
      if (!Number.isFinite(a)) throw new Error(`connection: snowflake: parameter ${i + 1} is not a finite number`);
      out[key] = Number.isInteger(a) && Math.abs(a) <= MAX_EXACT_INT ? { type: 'FIXED', value: String(a) } : { type: 'REAL', value: gFormat(a) };
    } else throw new Error(`connection: snowflake: parameter ${i + 1} has an unsupported type`);
  });
  return out;
}

function typeName(rt: RowType): string {
  const t = String(rt.type ?? '').toLowerCase();
  if (t === 'fixed') return typeof rt.precision === 'number' && typeof rt.scale === 'number' ? `NUMBER(${rt.precision},${rt.scale})` : 'NUMBER';
  if (t === 'text') return 'VARCHAR';
  if (t === 'real') return 'FLOAT';
  return t.toUpperCase();
}

function toRow(raw: unknown, rowType: RowType[], i: number): unknown[] {
  if (!Array.isArray(raw) || !raw.every(c => c === null || typeof c === 'string')) throw new SnowflakeDecodeError(`row ${i}: cells are not strings or null`);
  if (raw.length !== rowType.length) throw new SnowflakeDecodeError(`row ${i}: ${raw.length} cells for ${rowType.length} columns`);
  return raw.map((cell, j) => {
    if (cell === null) return null;
    try { return toCell(cell, rowType[j]); } catch (e) {
      if (e instanceof SnowflakeDecodeError) throw new SnowflakeDecodeError(`row ${i}: column ${String(rowType[j].name ?? '')} (${String(rowType[j].type ?? '')}): ${e.what}`);
      throw e;
    }
  });
}

function toCell(s: string, rt: RowType): unknown {
  const t = String(rt.type ?? '').toLowerCase();
  switch (t) {
    case 'fixed':
      if (typeof rt.scale === 'number' && rt.scale > 0) {
        if (!DECIMAL.test(s)) throw new SnowflakeDecodeError('not a decimal');
        return s;
      }
      if (!INTEGER.test(s)) throw new SnowflakeDecodeError('not an integer');
      return BigInt(s);
    case 'real': {
      const lower = s.toLowerCase();
      const special = lower === 'inf' || lower === '+inf' || lower === 'infinity' || lower === '+infinity' ? Infinity : lower === '-inf' || lower === '-infinity' ? -Infinity : lower === 'nan' ? NaN : undefined;
      if (special === undefined && !FLOAT.test(s)) throw new SnowflakeDecodeError('not a float');
      const f = special ?? Number(s);
      return Number.isFinite(f) ? f : gFormat(f);
    }
    case 'boolean':
      if (TRUE.has(s)) return true;
      if (FALSE.has(s)) return false;
      throw new SnowflakeDecodeError('not a boolean');
    case 'date':
      if (!INTEGER.test(s)) throw new SnowflakeDecodeError('date is not days since the epoch');
      return rfc3339(BigInt(s) * 86400n * NS);
    case 'timestamp_ntz': case 'timestamp_ltz': case 'timestamp_tz':
      return rfc3339(epochNs(s.split(' ', 1)[0]));
    default:
      return s;
  }
}

function epochNs(s: string): bigint {
  const dot = s.indexOf('.');
  const secStr = dot < 0 ? s : s.slice(0, dot);
  if (!INTEGER.test(secStr)) throw new SnowflakeDecodeError('timestamp is not seconds since the epoch');
  let ns = 0n;
  if (dot >= 0) {
    const frac = s.slice(dot + 1);
    if (!/^[0-9]{1,9}$/.test(frac)) throw new SnowflakeDecodeError('timestamp fraction');
    ns = BigInt(frac.padEnd(9, '0'));
    if (secStr.startsWith('-')) ns = -ns;
  }
  return BigInt(secStr) * NS + ns;
}

/** RFC 3339 in UTC with the fraction's trailing zeros trimmed: Go's time.RFC3339Nano. */
function rfc3339(totalNs: bigint): string {
  let sec = totalNs / NS;
  let frac = totalNs % NS;
  if (frac < 0n) { frac += NS; sec -= 1n; }
  const base = new Date(Number(sec) * 1000).toISOString().slice(0, 19);
  return frac === 0n ? `${base}Z` : `${base}.${frac.toString().padStart(9, '0').replace(/0+$/, '')}Z`;
}
