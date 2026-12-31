# Test data

Everything here is synthetic. No file holds a real host, account, incident,
credential, or provider payload.

| Path | What it is |
| --- | --- |
| `source/*.json` | Recorded PagerDuty REST API responses. A fixture server in the tests answers each request from `path` plus the `offset` query value. |
| `parity/cases.json` | The golden regression scenarios: a fixture, an activation config, and a fixed clock. |
| `golden/*.json` | Expected fact and generation output for each regression case. |
| `fixtures/*.json` | Recorded SDK `Result` fixtures (`complete-result.json` and `partial-result.json`) verified against the handler and SDK conformance harness. |

`parity_test.go` replays every case through this collector and compares it
with `golden/`: kind, stable key, schema version, source confidence,
observation time, payload (JSON-normalized), source reference, scope, and
generation. It does not compare `FactID`: the host builds that in its own
namespace (`CollectorExtensionFact`), so it differs by design.

## Regenerating fixtures

After an intentional change to fact emission, a source fixture, or a
regression case, regenerate the committed snapshots from the handler output
rather than editing JSON files by hand:

```sh
go test -run TestParityWithGoldenFixtures -update-golden .
go test -run TestResultFixturesAreCurrent -update .
go test -race -count=1 ./...
```

Review the resulting git diff carefully so unintended payload, key, or
state drift is caught before committing.

## Behavioral invariants covered by tests

The golden regression suite and unit tests pin the following standalone
collector invariants:

- **`FactID`.** Host-derived in the `CollectorExtensionFact` namespace and
  omitted from golden comparisons.
- **Partial state.** Any emitted coverage warning produces a `partial`
  SDK `Result` with a `warning` status while preserving all collected facts.
- **`freshness_hint` with an embedded URL.** The hint is a digest of the
  payloads. A case whose payloads embed the fixture server's ephemeral URL
  hashes different bytes in each run, so the digest is compared only for cases
  without it; the payloads themselves are compared for every case.
- **Pagination deduplication.** A fact repeated across offset pages is emitted
  once (first occurrence wins).
- **Malformed records.** A provider record without an ID is dropped with a
  coverage warning instead of failing the claim.
- **Path-parameter validation.** A provider identifier that is not a
  PagerDuty-shaped ID is never placed in a request path.
- **Transport security.** Plain `http` API URLs are refused unless the host is
  loopback, so the token never crosses a network in cleartext.
- **URL and secret redaction.** Query keys that match the collector blocklist
  or SDK sensitive-key predicate are removed from emitted URLs; integration
  facts carry an SDK `redactions` list naming the dropped key fields.
- **Fallback source reference URI.** `source_ref.uri` falls back to the API
  base URL when no usable URI remains, because the SDK requires one. The
  payload `source_url` is unchanged.
- **Claim deadline clamping.** The collector stops `min(2s, 5%)` before the
  claim deadline and returns `partial` (when incidents were already collected)
  or `retryable` (`claim_deadline_exceeded`).
