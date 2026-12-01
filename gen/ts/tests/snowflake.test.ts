// The Snowflake SQL API v2 connection (newSnowflakeSQL). Replays
// fixtures/connection/snowflake.v1.json, the cases the Go and Python
// connections replay too, plus transport behaviour and secret safety.
import { createServer, type IncomingMessage } from 'node:http';
import { once } from 'node:events';
import { readFileSync } from 'node:fs';
import { create, fromJson, toJson } from '@bufbuild/protobuf';
import { ValueSchema } from '@bufbuild/protobuf/wkt';
import { describe, expect, it } from 'vitest';
import { ConnectionError, SnowflakeDecodeError, newSnowflakeSQL } from '../src/kei/connection/index.js';
import { DatabaseQueries } from '../src/kei/connectors/database/v1/ops.js';
import { Dialect, RunQueryRequestSchema, RunQueryResponseSchema } from '../src/kei/connectors/database/v1/query_pb.js';

const CASES = JSON.parse(readFileSync(new URL('../../../fixtures/connection/snowflake.v1.json', import.meta.url), 'utf8'));
const JWT = 'synthetic-keypair-jwt';

interface Seen { method: string; url: string; headers: IncomingMessage['headers']; body: any }

async function serve(handler: (req: Seen) => [number, unknown]): Promise<{ url: string; seen: Seen[]; close: () => void }> {
  const seen: Seen[] = [];
  const server = createServer((req, res) => {
    let raw = '';
    req.on('data', chunk => { raw += chunk; });
    req.on('end', () => {
      const s: Seen = { method: req.method ?? '', url: req.url ?? '', headers: req.headers, body: raw ? JSON.parse(raw) : undefined };
      seen.push(s);
      const [status, body] = handler(s);
      res.statusCode = status;
      res.end(typeof body === 'string' ? body : JSON.stringify(body));
    });
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  if (!address || typeof address === 'string') throw new Error('missing address');
  return { url: `http://127.0.0.1:${address.port}`, seen, close: () => server.close() };
}

function conn(baseURL: string, token: () => Promise<string> = async () => JWT) {
  return newSnowflakeSQL({ baseURL, token, role: 'SYNTHETIC_READER', warehouse: 'SYNTHETIC_WH', database: 'SYNTHETIC_DB', schema: 'PUBLIC', pollIntervalMs: 1 });
}

function request(params: unknown[] = [], maxRows = 100n) {
  return create(RunQueryRequestSchema, {
    dialect: Dialect.SNOWFLAKE, sql: 'SELECT 1', maxRows,
    params: params.map(p => fromJson(ValueSchema, p as any)),
  });
}

describe('Snowflake parity cases', () => {
  it('decodes the shared envelope', async () => {
    const api = await serve(() => [200, CASES.decode.envelope]);
    try {
      const resp = await new DatabaseQueries(conn(api.url)).runQuery(request([], BigInt(CASES.decode.max_rows)));
      expect(toJson(RunQueryResponseSchema, resp)).toEqual(CASES.decode.response);
    } finally { api.close(); }
  });

  it('sends the shared bindings', async () => {
    const api = await serve(() => [200, CASES.decode.envelope]);
    try {
      await new DatabaseQueries(conn(api.url)).runQuery(request(CASES.bindings.params));
      expect(api.seen[0].body.bindings).toEqual(CASES.bindings.expect);
    } finally { api.close(); }
  });

  for (const d of CASES.drift) {
    it(`refuses drift: ${d.name}`, async () => {
      const api = await serve(() => [200, d.envelope]);
      try {
        await expect(conn(api.url).query('SELECT 1', [], 5n)).rejects.toBeInstanceOf(SnowflakeDecodeError);
      } finally { api.close(); }
    });
  }
});

describe('newSnowflakeSQL', () => {
  it('posts one statement with the key-pair JWT and the context', async () => {
    const api = await serve(() => [200, CASES.decode.envelope]);
    try {
      await conn(api.url).query('SELECT 1', [], 5n);
      const s = api.seen[0];
      expect([s.method, s.url]).toEqual(['POST', '/api/v2/statements']);
      expect(s.headers.authorization).toBe(`Bearer ${JWT}`);
      expect(s.headers['x-snowflake-authorization-token-type']).toBe('KEYPAIR_JWT');
      expect(s.body).toMatchObject({ statement: 'SELECT 1', role: 'SYNTHETIC_READER', warehouse: 'SYNTHETIC_WH', database: 'SYNTHETIC_DB', schema: 'PUBLIC', parameters: { MULTI_STATEMENT_COUNT: '1' } });
      expect(s.body.timeout).toBeGreaterThan(0);
    } finally { api.close(); }
  });

  it('fetches partitions only until max_rows is exceeded', async () => {
    const api = await serve(s => s.method === 'POST'
      ? [200, { statementHandle: 'h2', resultSetMetaData: { rowType: [{ name: 'N', type: 'fixed', precision: 38, scale: 0 }], partitionInfo: [{}, {}, {}] }, data: [['1'], ['2']] }]
      : [200, { data: [['3'], ['4']] }]);
    try {
      const result = await conn(api.url).query('SELECT N', [], 3n);
      expect(result.rows.map(r => r[0])).toEqual([1n, 2n, 3n]);
      expect(result.truncated).toBe(true);
      expect(api.seen.map(s => s.url)).toEqual(['/api/v2/statements', '/api/v2/statements/h2?partition=1']);
      expect(api.seen[1].headers.authorization).toBe(`Bearer ${JWT}`);
    } finally { api.close(); }
  });

  it('polls an asynchronous statement', async () => {
    let polls = 0;
    const api = await serve(s => {
      if (s.method === 'POST') return [202, { code: '333334', statementHandle: 'h3' }];
      polls++;
      return polls < 2 ? [202, { statementHandle: 'h3' }] : [200, { statementHandle: 'h3', resultSetMetaData: { rowType: [{ name: 'N', type: 'text' }] }, data: [['done']] }];
    });
    try {
      const result = await conn(api.url).query("SELECT 'done'", [], 10n);
      expect(result.rows).toEqual([['done']]);
      expect(api.seen.slice(1).every(s => s.url === '/api/v2/statements/h3')).toBe(true);
    } finally { api.close(); }
  });

  for (const [status, kind, retryable] of [[401, 'unauthorized', false], [403, 'forbidden', false], [422, 'invalid', false], [429, 'rate_limited', true], [503, 'unavailable', true]] as const) {
    it(`maps ${status} without the body or the token`, async () => {
      const api = await serve(() => [status, { message: "Object 'SECRET_TABLE_NAME' does not exist" }]);
      try {
        const err = await conn(api.url).query('SELECT 1', [], 1n).catch(e => e);
        expect(err).toBeInstanceOf(ConnectionError);
        expect([err.kind, err.status, err.retryable]).toEqual([kind, status, retryable]);
        expect(String(err)).not.toContain('SECRET_TABLE_NAME');
        expect(String(err)).not.toContain(JWT);
      } finally { api.close(); }
    });
  }

  it('stops before the call when the token fails', async () => {
    const api = await serve(() => [200, {}]);
    try {
      await expect(conn(api.url, async () => { throw new Error('key unavailable'); }).query('SELECT 1', [], 1n)).rejects.toThrow();
      expect(api.seen).toHaveLength(0);
    } finally { api.close(); }
  });

  it('refuses an unsupported binding and a bad config', async () => {
    const api = await serve(() => [200, {}]);
    try {
      await expect(conn(api.url).query('SELECT ?', [['a']], 1n)).rejects.toThrow();
      expect(api.seen).toHaveLength(0);
    } finally { api.close(); }
    expect(() => newSnowflakeSQL({ baseURL: '', token: async () => JWT })).toThrow();
    expect(() => newSnowflakeSQL({ baseURL: 'https://x.example/?q=1', token: async () => JWT })).toThrow();
    expect(JSON.stringify(newSnowflakeSQL({ baseURL: 'https://x.example', token: async () => JWT }))).not.toContain(JWT);
  });
});
