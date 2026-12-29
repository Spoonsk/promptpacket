# Redaction test corpus

This directory holds the synthetic corpus that hammers the deterministic
redaction engine in [`internal/redaction`](../). Redaction runs at capture
time before anything is stored: a miss is a credential leak into git history,
so the corpus is the load-bearing safety test that keeps rules honest.

- **Synthetic only.** Every value in every prompt is invented for the corpus.
  Never copy a real secret, token, password, hostname or user value from your
  environment, `.env`, a real session, this machine or git history. Never quote
  a real secret in a commit, issue or report. If you hit a real miss in the
  wild, reproduce it with a synthetic value of the same shape (see
  [`SECURITY.md`](../../../SECURITY.md)).
- **Every miss becomes a permanent case.** Whenever a real redaction miss is
  found (in review, in the wild or in a field test), add a synthetic case with
  the same shape here. Do not delete the case when the rule is fixed; it is
  the regression test.
- **Recall over precision.** The engine may over-redact commit SHAs, UUIDs,
  public certificates, example keys and other near-misses; that is an accepted
  loss, never a false-positive failure. Near-misses are measured and reported
  as acceptable-loss metrics, not enforced as failures.
- **No invented threshold.** The embedded runner reports per-category catch
  rates; the trusted threshold is the maintainer's call once the corpus exists.
  Do not add a pass bar or percentage gate to CI or the embedded runner.
- **Org/repo corpus gate (`rules test --corpus`).** Org- and repo-supplied
  synthetic cases in the same format load through `corpus.LoadPath` and run
  with `promptpacket rules test --corpus <dir-or-file> [--json]` against the
  effective stack; unlike the embedded report-only runner, any secret-bearing
  per-case miss fails that command non-zero (near-miss over-redaction remains
  acceptable-loss, reported not failed). See
  [`docs/redaction-rules.md`](../../../docs/redaction-rules.md) for stack,
  layer-in-force, input bounds and exit-code details.

## Layout

```
internal/redaction/corpus/
  README.md          this file
  corpus.go          loader, validator, evaluator and report renderer
  corpus_test.go     runner/corpus mechanics tests
  cases/*.json       synthetic cases (any file matching cases/*.json is embedded)
```

Run it from the repository root:

```bash
go run ./cmd/redaction-corpus
```

The report prints per-category catch rates for secret-bearing cases, an
acceptable-loss over-redaction metric for near-misses, misses (case id,
category, expected-vs-actual placeholder types and synthetic-value survival
count only) and near-miss detail. It never prints prompt text or secret values.

Exit status:

| code | meaning |
| --- | --- |
| 0 | corpus validated and evaluated; report printed (catch-rate misses are report-only) |
| 1 | malformed corpus or redaction engine error |
| 2 | usage error (unknown argument) |

**CI usage:** the `test` job in `.github/workflows/ci.yml` runs
`go run ./cmd/redaction-corpus` on Linux and Windows right after `go test`, so
the report is visible in CI logs. CI fails only on a malformed corpus or a
redaction engine error; it does **not** gate on a catch-rate percentage.
`go test ./...` runs the corpus mechanics tests and the engine unit tests.
This embedded report-only behavior is distinct from org/repo-supplied cases
evaluated by `promptpacket rules test --corpus`, which is a per-case gate where
any secret-bearing miss exits non-zero.

## Case format

Every `cases/*.json` file is a JSON object with one key, `cases`, holding an
array of case objects (each file bounded at 4 MiB for `rules test --corpus`;
directory inputs read direct `*.json` files only, non-recursively):

```json
{
  "cases": [
    {
      "id": "credentials/password/example-case",
      "category": "credentials/password",
      "description": "One-line note on the shape this synthetic case covers.",
      "prompt": "The password is CORPUS-pass-example for the synthetic test.",
      "expectedPlaceholders": { "password": 1 },
      "syntheticSecrets": ["CORPUS-pass-example"]
    }
  ]
}
```

| field | required | meaning |
| --- | --- | --- |
| `id` | yes | Stable unique slug: lowercase letters, digits, `.`, `_`, `-`, `/` (e.g. `api-keys/openai/project-key`). It is printed in reports and miss details; it must not contain a secret. |
| `category` | yes | Lowercase slug grouping cases for catch-rate reporting (e.g. `api-keys/openai`, `near-misses/sha`). Categories starting with `near-misses/` are acceptable-loss categories. |
| `description` | yes | Short human note on the shape. Not printed in the report. |
| `prompt` | yes | The realistic synthetic prompt snippet run through the redactor. Must contain a synthetic marker word (case-insensitive: `synthetic`, `fake`, `example`, `corpus`, `placeholder`, `notreal`, `not-real`, `not a real`, `do-not-use`, `dummy`, `sample`, `fixture`). This marker guard is a hygiene heuristic, **not proof** that a prompt is synthetic: never paste real session text or real secrets, and construct values for the corpus. |
| `expectedPlaceholders` | secret-bearing cases only | Map of placeholder type -> minimum placeholder count that must appear in the redacted output. Every type must be in the vocabulary below and every count must be positive. Extra placeholders beyond the minimum are allowed (aggressive redaction). |
| `syntheticSecrets` | optional (recommended) | List of synthetic literals that appear verbatim in `prompt` and must not survive verbatim in the redacted output after placeholder tokens are stripped. This strengthens the catch check without ever printing values. Not allowed on near-miss cases. Values must be at least 6 characters, must not be placeholder syntax, and must not overlap the placeholder vocabulary or a synthetic marker word (for example `password`, `api-key`, `example`, `exam`), because such values would falsely appear to survive after redaction. |
| `acceptableLoss` | near-miss cases only | Set `true` for a `near-misses/` case. No expectations are declared: whether the engine redacts it or leaves it untouched is acceptable. Over-redaction is reported as an acceptable-loss metric. |

Validation is strict: unknown JSON fields, trailing data, duplicate ids,
malformed slugs, missing synthetic markers, unknown placeholder types,
placeholder/marker-overlapping `syntheticSecrets`, or expectation fields on
near-miss cases make the loader fail (exit 1) without echoing prompt text or
synthetic values.

### Catch semantics

A secret-bearing case is **caught** when both hold:

1. every type in `expectedPlaceholders` appears at least its declared minimum
   number of times in the redacted output; and
2. none of the case's `syntheticSecrets` appears verbatim in the redacted
   output once placeholder tokens (`[REDACTED:...]`) are removed from the
   output being checked.

Anything else is reported as a miss with expected-vs-actual placeholder type
counts and the count of synthetic literals that survived (never the literals).
Extra placeholder types or counts beyond the expectation do not fail a case:
aggressive redaction is allowed to mangle more.

### Idempotence contract

`Redact` is implemented as a bounded internal fixpoint (up to 8 passes) so
strict idempotence holds by construction: `Redact(Redact(x)) == Redact(x)` and
a second call inserts zero placeholders (the corpus test verifies this across
every case, and `FuzzRedactIdempotent` checks it). Recall-first applies at the
placeholder boundary:

- a standalone high-entropy opaque token adjacent to an existing placeholder
  (space, newline, quote, `=`, angle-bracket, or immediate) is always redacted,
  never exempted;
- an ambiguous opaque assignment-key prefix immediately before `=` plus an
  existing placeholder is redacted as `[REDACTED:secret]` in the same `Redact`
  call as its value (including attached opaque values and leading opaque
  punctuation), so no later pass re-redacts a raw key prefix;
- clean structured sensitive keys (`APP_DB_PASSWORD_PROD_2026_R8K4M2=`,
  `DB-PASSWORD-2026-X9K4=`, `_API_KEY_2026_R8K4M2=`,
  `longNumberedPassword2026=`, lowercase concatenated keyword+suffix keys,
  numbered-prefix env keys such as `SERVICE2_PASSWORD=`,
  `VERSION3_SECRET=`, `POSTGRES15_PASSWORD_HASH=`, `VERSION2_API_KEY=`,
  and clean keys with leading opaque punctuation like `/APP_DB_PASSWORD_PROD=`)
  are preserved as structured keys and stay unchanged on later passes, in
  colon, spaced-equals, quoted-value and quoted-key assignment styles
  (`SERVICE2_PASSWORD: value`, `SERVICE2_PASSWORD = value`,
  `SERVICE2_PASSWORD="value"`, `"SERVICE2_PASSWORD": "value"`) as well as
  equals style;
- context rules (headers, XML elements, JSON/quoted values, name/value lists,
  assignments and non-multiword phrases) redact raw text before and after an
  existing placeholder while leaving the placeholder token itself intact; a
  balanced double-bracket wrapper around a placeholder (`[[REDACTED:<type>]]`)
  is preserved intact, and phrase `for`/`to` labels treat existing placeholders
  as atomic so a connector never matches the `:` inside `[REDACTED:<type>]` (a
  `for`/`to` label ending in a placeholder with no trailing connector preserves
  the placeholder and redacts an adjacent raw token run recall-first);
  an unquoted assignment value that starts with an existing placeholder still
  redacts its raw tail in the same pass, stopping at structural JSON/query
  delimiters (`&`, `,`, `]`, `}`, `)`) so a following field is never swallowed;
- a sensitive colon assignment with a `#`-leading value redacts that content
  recall-first (and still redacts a following next-line value); YAML comment
  semantics are preserved for non-sensitive keys and block-scalar indicators;
- a sensitive assignment on the next line is refused as the previous sensitive
  key's value regardless of key style (unquoted, single-quoted, double-quoted),
  so `password:` / `The password is:` followed by `API_KEY=...`, `username=...`,
  or `SERVICE2_PASSWORD=[REDACTED:password]` preserves the next line's key,
  placeholder type and existing placeholder instead of swallowing or retyping
  it; a next-line sensitive assignment of a different type keeps its own type;
- a non-multiword phrase value (username/hostname/user/login) adjacent to an
  existing placeholder extends over the following run of raw non-prose tokens
  in the same pass (stopping at a prose stopword or punctuation boundary), so a
  value of 8+ content tokens converges within the bounded pass budget instead of
  exhausting it;
- a malformed unclosed `[REDACTED:` literal in the input is left untouched
  (trailing text on that line after the unclosed token is not redacted) so
  placeholder syntax is never corrupted, including when it appears in a phrase
  label; the engine never emits such a literal, so this is a negligible
  accepted edge.

### Accepted edges

These are documented recall-first, best-effort boundaries rather than failures;
any wild miss of one of these shapes still becomes a permanent corpus case.

- Unclosed quotes (straight and curly) and unclosed JSON quoted pairs fall back
  to redacting the remainder of the line/bound; a quoted value wrapped over
  multiple lines is not joined.
- Malformed XML: an unclosed comment scans the remainder for sensitive
  elements; a missing or mismatched closing tag falls back to redacting the
  rest of the line (which may consume malformed trailing markup); a self-closing
  sensitive element redacts its attribute values and sensitive attribute names
  are scanned on any element. An opening tag with no closing `>` is skipped, and
  XML entity decoding / namespace resolution is not performed.
- Phrase labels accept square-bracket labels including nested and unclosed
  brackets, while existing placeholders in a label are atomic and never split
  at the `:` inside `[REDACTED:<type>]`; labels remain line-scoped (no
  multi-line labels). A `for`/`to` label ending in a placeholder with no
  trailing connector preserves the placeholder and redacts an adjacent raw
  token run recall-first.
- Connection-string key-value matching accepts single-token keys and common
  multi-word ADO.NET/JDBC key names (User Id, Data Source, Network Address,
  Initial Catalog, Trust Server Certificate, Integrated Security, Application
  Name, User Name); a connection string needs a server/host endpoint key plus a
  credential key (password/pwd/passwd or username/user/user id/userid/uid/login)
  to be redacted whole as `connection-string`.
- Space-separated command/environment assignments cover Dockerfile `ENV KEY
  value` (including backslash line continuations `ENV KEY \` and `ENV KEY=\`
  followed by the value on the next line), Windows `setx` with `/M`, `/S host`,
  `/U user` and `/P password` flags and bare or quoted variable names,
  PowerShell `set KEY value`, `set "KEY" value` and `set -Name KEY -Value
  value`, `Set-Variable -Name KEY -Value value`, `aws configure set KEY value`
  with options before, between or after the subcommands (`--profile`, `--region`,
  ...), `gh secret set KEY --body value` with global flags before the
  subcommand, `npm config set KEY value`, `keytool -storepass/-keypass`, and
  `redis-cli -a/--pass`. A generic PowerShell `set` is not treated as the alias
  when immediately preceded by a tool subcommand word (`configure`, `config`,
  `secret`, `option`); other tool-specific subcommand spellings are not
  covered. Option parsing after `aws`/`gh` skips option tokens heuristically
  (known boolean flags take no argument); exotic option syntax is not covered.
- Basic/bearer edge shapes accept a single quote/angle/square/paren wrapper
  around the credential and widen a balanced `[...]` wrapper to one placeholder,
  while never rewriting an existing `[REDACTED:...]` placeholder. Basic accepts
  `_`, `.` and `~` as token characters. Tokens shorter than 8 bytes and common
  auth-prose words (`bearer authentication`, `basic authentication`, ...) are
  still left untouched.

No idempotence exception is needed: where a raw key prefix and a standalone
opaque token are indistinguishable, redaction happens inside the first `Redact`
call (over-redaction is acceptable) rather than leaving a raw high-entropy
token. Opaque random tokens containing a sensitive keyword in the middle with
numeric suffixes (e.g. `abcdefpassword2026=`) are NOT treated as clean
structured keys and redact recall-first.

### Near-miss acceptable-loss semantics

A near-miss case has `acceptableLoss: true` and a `near-misses/<shape>`
category. The runner reports:

- over-redacted counts and rate per near-miss category (the false-positive
  metric), and
- a detail line per near-miss (`[OVER] ... over-redacted (type=count)` or
  `[OK] ... untouched`).

Both outcomes are acceptable. Do not tune rules to keep SHAs, UUIDs, public
certificates, example keys or public URLs untouched; over-redacting them is an
accepted loss under the aggressive-redaction policy. If a near-miss starts
being redacted, that is reported, not failed.

## Placeholder vocabulary

Placeholders are inline text of the form `[REDACTED:<type>]` where `<type>` is
from this controlled lowercase kebab-case vocabulary (owned by
`internal/redaction/types.go`; see `IsKnownType`). The generic fallback for
opaque strings that no specific format or context keyword identifies is
`[REDACTED:secret]`.

| type | emitted for |
| --- | --- |
| `api-key` | standard provider key formats: OpenAI `sk-`/`sk-proj-`, Anthropic `sk-ant-`, AWS `AKIA`/`ASIA` access key ids, GitHub `gh[pousr]_`/`github_pat_`, GitLab `glpat-`, Slack `xox*`, Stripe `sk_live_`/`rk_live_`, Google `AIza`, SendGrid `SG.`, npm `npm_`, PyPI `pypi-`, Hugging Face `hf_`; also api-key context keywords/headers/query params |
| `password` | password/passphrase/passcode/pwd and shorthand `pw`/`db_pw`/`PW` context keywords and keys (`PASSWORD=`, JSON/YAML `password`, JSON numeric values, XML `<password>` (including self-closing/malformed XML fallbacks), phrase connectors, SQL `PASSWORD`/`IDENTIFIED BY`, password command flags (`sshpass -p`, `mysql -p`, `docker login -p`, `keytool -storepass/-keypass`, `redis-cli -a/--pass`), quoted passphrases) and space-separated forms (`ENV KEY value` including backslash line continuations, `setx` flags/quoted variable, PowerShell `set KEY value`/`set "KEY" value`/`set -Name KEY -Value value`, `Set-Variable -Name KEY -Value value`, `aws configure set KEY value` with options, `gh secret set KEY --body value` typed from the secret name, `npm config set password value`) |
| `secret` | generic secret keywords/keys (`*SECRET*`, client secret, "the secret is ...", `X-Secret`), `aws configure set aws_secret_access_key ...`, `gh secret set` with an unclassified name, and **entropy-only opaque strings** (the generic fallback) |
| `token` | generic token/session/cookie/auth keywords, keys (including `authorization` and concatenated uppercase names), raw `Authorization`/`Cookie`/`Set-Cookie`/`X-Auth-Token`/`X-Access-Token`/`X-API-Token` header values, quoted JSON `authorization` values, token phrases, `npm config set ...:_authToken <value>` |
| `bearer-token` | the token after `Bearer` (scheme word survives), including quoted/bracket/angle/paren-wrapped bare tokens and a quoted token after a header scheme |
| `basic-auth` | the base64-looking credential after `Authorization: Basic` / `Basic`, including quoted/bracket/angle/paren-wrapped bare tokens, tokens containing `_`, `.` or `~`, and a quoted token after a header scheme |
| `jwt` | three-part `eyJ...` JWT (outranks `bearer-token` when both match) |
| `connection-string` | database/cache/broker URIs (`postgres(ql)://`, `mysql://`, `mariadb://`, `mongodb(+srv)://`, `redis(s)://`, `amqp(s)://`, `mssql://`, `sqlserver://`, `jdbc:<driver>://`, ...) and `Server=...;Password=...` / `User Id=...` / `uid=...` key-value connection strings (server/host endpoint key plus a credential key; prose prefix is not absorbed into the first key, and multi-word keys such as `User Id` are supported) |
| `credentialed-url` | any URL with userinfo: `user:pass@`, empty username `:pass@`, or token-only `token@` (e.g. `https://user:pass@host/...`, `https://:pass@host/...`, `ftp://...`); outranks provider formats inside the URL |
| `credential` | `curl -u`/`--user` `user:pass` values (separate, attached `-u<user:pass>`, quoted, or `=`) and credential context keywords |
| `private-key` | PEM/PGP private key blocks (`-----BEGIN ... PRIVATE KEY-----` ... `-----END ...`) and private-key keywords/phrases |
| `username` | username/user/login/uid/user id keys and phrases (`USER=`, `DB_USER=`, `PGUSER=`, `uid=`, `User Id=`, `"userName"`, `the username is ...`, `the user is ...`, `the user id is ...`, `the uid is ...`, `log in as ...`), setx `/U` user flag, including usernames inside key-value connection strings |
| `hostname` | internal hostnames (`*.internal`, `*.local`, `*.corp`, `*.lan`, `*.intranet`, `*.private`, `*.localdomain`, `*.svc`, `*.consul`, `*.home.arpa`), host/hostname/server-name keys (including `DBHOST`) and phrases (`the host is ...`, `the host name is ...`, `the server name is ...`), setx `/S` host flag for hostname-shaped values |
| `ip-address` | private/link-local IPv4 addresses (`10/8`, `172.16/12`, `192.168/16`, `169.254/16`) |

Typed placeholders preserve review signal (the reviewer still sees that a key,
connection string or username was present); generic typing is acceptable where
formats are indistinguishable. Rule precedence is deterministic: known formats
beat context keywords, which beat entropy-only opaque strings; within known
formats the more specific type wins on overlap (for example
`Authorization: Bearer sk-...` -> `[REDACTED:api-key]`, `Bearer <jwt>` ->
`[REDACTED:jwt]`, a credentialed URL containing a token ->
`[REDACTED:credentialed-url]`). Redaction is idempotent: already-redacted
placeholders are left alone.

## Categories covered

Secret-bearing categories (catch rates are reported per exact category):

- `credentials/password` — natural phrase, quoted assignment, escaped quoted
  value, JSON/YAML config, bare opaque high-entropy value (16+ chars)
- `api-keys/<provider>` — `openai`, `anthropic`, `aws`, `github`, `gitlab`,
  `slack`, `stripe`, `google`, `sendgrid`, `npm`, `huggingface`, `pypi`,
  `openrouter`
- `tokens/bearer`, `tokens/jwt`, `tokens/basic`, `tokens/curl`,
  `tokens/cookie` — bearer/basic also redact short all-lowercase tokens
  (8-19 letters, including hyphenated tokens such as `winter-token`) unless
  the word is common auth prose such as `bearer authentication` /
  `basic authentication`; quoted/bracket/angle/paren-wrapped tokens and quoted
  tokens after a header scheme are covered, and Basic accepts `_`, `.` and `~`
- `connection-strings/postgres`, `mysql`, `mongodb`, `redis`, `amqp`, `jdbc`,
  `sqlserver` (including key-value `User Id` / `uid` connection strings without
  a password key and prose-prefixed connection strings)
- `urls/credentialed` — user:pass, empty-username `:pass@`, token-only
  userinfo `token@`, provider tokens inside userinfo
- `env-dump` — full `.env` file, shell exports, JSON env map, concatenated
  uppercase keys (`env-dump/concatenated`: `PGPASSWORD`, `PGUSER`,
  `DBPASSWORD`, `DBHOST`, `SECRETKEY`, `CLIENTSECRET`), long numbered key
  idempotence (`env-dump/long-numbered`), key-style idempotence
  (`env-dump/key-style`: uppercase/mixed hyphenated, leading underscore,
  camelCase/mixed-case, lowercase concatenated/keyword-embedded keys with
  numeric/letter suffixes, numbered-prefix env keys like `SERVICE2_PASSWORD`
  and `POSTGRES15_PASSWORD_HASH`, leading-punctuation clean/opaque keys),
  unquoted multi-word assignment values including stopwords and 8+ word
  passphrases (`env-dump/multiword-unquoted`: `PASSWORD=...`, spaced equals,
  uppercase `CLIENT_SECRET`, underscore `api_key`/`access_token`,
  hyphenated `db-password`), and space-separated forms
  (`env-dump/dockerfile`: Dockerfile `ENV` including backslash line
  continuations; `env-dump/windows`: `setx` flags (`/M`, `/S host`, `/U user`,
  `/P password`) and quoted variable names; `env-dump/powershell`: `set KEY
  value`, `set "KEY" value`, `set -Name KEY -Value value`, `Set-Variable`;
  `env-dump/aws-cli`: `aws configure set` with options before, between or after
  the subcommands; `env-dump/gh-cli`: `gh secret set --body` with global flags
  before the subcommand; `env-dump/npm-cli`: `npm config set KEY value`)
- `tool-output/env` — `printenv`, `docker inspect`, `curl -v` headers, npmrc
  auth token, `npm config set ...:_authToken`
- `base64/opaque` — standalone base64, hex blob, base64 in JSON, data URI,
  opaque tokens adjacent to existing placeholders (space/newline/quote/`=`/
  angle), including keyword-containing or `KEY`-ending opaque tokens, opaque
  tokens ending sensitive keywords (`password`, `secret`, etc.) before
  `=[placeholder]`, and opaque tokens with sensitive keyword in the middle plus
  numeric suffix that must still redact recall-first
- `context-keyword` — natural phrases, query parameters, raw auth headers
- `context-keyword/hyphenated-phrase` — hyphenated natural-language phrases
  (`db-password is …`, `x-api-key is …`, `service-secret/username/host is …`)
  redact; compound headers/assignments (`X-API-Key: [REDACTED:…]`) stay
  untouched and idempotent
- `context-keyword/phrase` — connector variants (`is:`, `is :`, `is =`,
  `: is`, `for <label> is`, `to <label> is`, `for <label>:`,
  `for/to <label> =`, parenthesised `(for <label>)` / `(to <label>)` labels)
  and parenthesized/quoted/curly-quoted parenthetical values across keyword
  types; labels are line-bounded with no small fixed length cap, square-bracket
  labels (`[<label>]`, including nested and unclosed brackets) are accepted,
  and a label may be an existing placeholder without ever matching the `:` inside
  `[REDACTED:<type>]`; a `for`/`to` label ending in an existing placeholder with
  no trailing connector preserves the placeholder and redacts an adjacent raw
  token run recall-first (stopping at prose stopwords/punctuation); username
  phrases include `the user id is ...`/`the uid is ...`, hostname phrases include
  `the host name is ...`/`the server name is ...`, and password phrases include
  `the passcode is ...`; unquoted multi-word
  passphrase values are redacted through the end of the line/clause
  (recall-first; a wrapper line break is handled by redacting the value on the
  next non-empty line, while wrapped multi-line passphrase continuations are
  still line-scoped — each line is handled independently); unclosed quoted
  phrase values fall back to redacting the line-end remainder; phrase values
  starting with `#` or `# ` after any connector form (`is`, `is:`, `:`,
  `for <label> is/colon/=`, `to <label> is/colon/=`) are redacted; when
  existing placeholders appear in the value, raw text before and after them is
  redacted while the placeholders stay intact (idempotent); for non-multiword
  types a run of raw tokens adjacent to an existing placeholder is redacted in
  one pass (8+ content tokens converge without exhausting the fixpoint budget)
  while ordinary prose after the value is preserved
- `context-keyword/placeholder` — raw text before/after an existing
  placeholder is redacted across headers, XML, quoted/JSON values,
  name/value lists, assignments and phrases without corrupting placeholders; a
  balanced double-bracket wrapper (`[[REDACTED:<type>]]`) survives intact and
  raw token tails after `for`/`to` placeholder labels are redacted recall-first
- `context-keyword/assignment` — sensitive assignments on the same line after
  a non-sensitive key (`config: password = ...`, `note: token=...`); unquoted
  sensitive assignment values (including multi-word passphrases with stopwords
  inside them) are redacted through the end of the clause/line in one pass,
  preserving clear shell clause separators (`&&`, `||`, spaced `|`) and
  trailing sentence punctuation; a sensitive assignment on the next line is
  refused as the previous sensitive key's value for unquoted, single-quoted and
  double-quoted keys (preserving key, placeholder type and existing
  placeholder); unclosed quoted assignment values (including JSON quoted pairs)
  fall back to redacting the line-end remainder; sensitive colon keys with
  `#`-leading values (short, low-entropy or spaced comment text) redact
  recall-first, including quoted and hyphenated keys and both the same-line `#`
  content and a following next-line value; YAML comments stay untouched for
  non-sensitive keys; raw around existing placeholders redacts
- `context-keyword/delimiters` — Go `:=`, arrow `->`/`=>`
- `context-keyword/comparison` — `==`, `===`, `!=`, `!==` with sensitive keys
- `context-keyword/sql` — SQL `PASSWORD '<value>'` and `IDENTIFIED BY`
- `context-keyword/command-flags` — `sshpass -p`, `mysql -p` attached/separate,
  `docker login -p`, `keytool -storepass/-keypass`, `redis-cli -a/--pass`
- `tokens/curl` — separate/attached/quoted `-u`/`--user`, including
  provider-shaped usernames where the whole credential placeholder wins
- `config/json` — quoted sensitive keys with spaces/non-key characters and
  slashes, single-quoted keys, numeric values, quoted `authorization` key,
  unclosed quoted pair line-end fallback, raw text around existing placeholders
- `config/yaml` — value on next line, block scalar `|` (indicator comment
  preserved), escaped quote, comment-then-next-line value (colon `#` content
  and next-line value both redacted recall-first), single-quoted spaced keys
- `config/yaml-list` — split `name: <key>` / `value: <value>` items including
  quoted or spaced sensitive names (`db password`, `API KEY`) and raw around
  existing placeholders
- `config/xml` — `<password>`, `<host>` elements including mixed-case tags,
  multi-line element content and CDATA sections (CDATA wrapper preserved),
  raw text around existing placeholders, sensitive elements inside XML comments
  (commented-out markup is scanned too), and malformed XML recall-first
  fallbacks (unclosed comment scans remainder, missing/mismatched closing tag
  redacts line, self-closing sensitive element value attribute and sensitive
  attribute names redacted)
- `usernames` — natural phrase, `the user is`, `the user id is`, `the uid is`,
  `log in as`, env assignment, JSON config, `uid`/`User Id` assignments, and
  usernames in key-value connection strings
- `internal-hostnames` — internal FQDN, host/host-name/server-name phrase, env host, URL host,
  private IPv4, link-local `169.254/16` IPv4, bare alphabetic hostname token
  adjacent to an existing placeholder (recall-first)
- `near-misses/sha`, `near-misses/uuid`, `near-misses/example-key`,
  `near-misses/public-url`, `near-misses/public-cert`,
  `near-misses/placeholder-text` (acceptable-loss categories)

## Adding a case

1. Pick the narrowest category that describes the shape (create a new
   subcategory if a new provider/shape warrants it; keep `near-misses/` for
   acceptable-loss cases and `credentials/password` etc. for secret-bearing
   cases).
2. Add a case object to the relevant file in `cases/` (or a new
   `cases/<name>.json` file — every `cases/*.json` is embedded, processed in
   sorted file-name order).
3. Invent a synthetic value that carries a marker word (`CORPUS`, `FAKE`,
   `EXAMPLE`, ...) where the format allows, put it in `prompt`, list the exact
   literals in `syntheticSecrets`, and declare the typed placeholder count in
   `expectedPlaceholders`. Realistic prompt snippets beat isolated tokens:
   paste-shaped text, headers, config snippets, `.env` blocks, tool output.
4. Run `go run ./cmd/redaction-corpus` and, for the full suite,
   `go test ./...`.
5. If the case is a genuine miss for a new secret shape: fix the engine in
   `internal/redaction`, add an exact-output unit test in
   `internal/redaction/redaction_test.go`, and keep the corpus case as the
   regression. Do not weaken the case to make it pass.
6. If the shape is a near-miss: set `acceptableLoss: true`, put it under
   `near-misses/<shape>`, and do not declare expectations.

Example near-miss case:

```json
{
  "id": "near-misses/uuid/example-id",
  "category": "near-misses/uuid",
  "description": "Synthetic UUID request id: over-redaction is acceptable loss, not a failure.",
  "prompt": "Example request id 3f2a9c4e-7b1d-4e8a-9c2f-6a0d1e3b5c7f is public.",
  "acceptableLoss": true
}
```

Example multi-redaction secret case (counts are minimums):

```json
{
  "id": "env-dump/example-dotenv",
  "category": "env-dump",
  "description": "Synthetic .env snippet with a password and an api key.",
  "prompt": "Synthetic example .env:\nPASSWORD=CORPUSpassExample\nAPI_KEY=sk-CORPUSfakeCORPUSfake",
  "expectedPlaceholders": { "password": 1, "api-key": 1 },
  "syntheticSecrets": ["CORPUSpassExample", "sk-CORPUSfakeCORPUSfake"]
}
```
