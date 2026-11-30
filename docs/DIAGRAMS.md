# Warden — System diagrams

Three views of the same system:

1. **Components (HLD):** what runs where and who calls whom.
2. **Scan request sequence:** what happens, in order, when a user asks for a scan.
3. **Waiver governance flow:** how an exception goes from a chat message to the engine.

## 1. Components

Chat and CI share one Go engine. The LLM sits beside the pipeline and never decides a finding.

```mermaid
flowchart TB
  user([Developer]) -->|HTTPS + WebSocket<br/>warden.vinayagarwal.com| worker

  subgraph cf[Cloudflare]
    worker["Worker<br/>routeAgentRequest · static UI · /eval/* (token-gated)"]
    agent["WardenAgent · Durable Object<br/>chat history · SQLite: scans, waivers, audit, cache<br/>one instance per workspace"]
    ai["Workers AI<br/>Llama 3.3 70B (agent + summaries)<br/>gpt-oss-120b (eval judge)"]
    wf["ScanWorkflow · Workflows<br/>resolve SHA → warm → cache → analyze → summarize"]
    an["Analyzer · Go in Cloudflare Containers<br/>tarball → in-memory snapshot → 12 rules<br/>policy-as-code + waivers"]
    worker --> agent
    agent -->|LLM calls| ai
    agent -->|runWorkflow| wf
    wf -->|reportProgress / reportComplete| agent
    wf -->|summarize| ai
    wf -->|POST /v1/scans| an
  end

  gh[(GitHub API)]
  wf -->|ref → SHA| gh
  an -->|tarball| gh

  ci["CI · warden scan .<br/>same Go binary · exit 0/1 · SARIF"] -.->|same engine + policy| an
```

## 2. Scan request sequence

The chat turn ends as soon as the Workflow starts, so the user never waits on a scan. The result arrives later as a posted message. In local tests the whole sequence took about 4 s.

```mermaid
sequenceDiagram
  autonumber
  participant B as Browser (React UI)
  participant A as WardenAgent (Durable Object)
  participant L as Workers AI (Llama 3.3)
  participant W as ScanWorkflow
  participant G as Analyzer (Go container)
  participant H as GitHub

  rect rgba(128,128,128,0.08)
  note over B,W: Chat turn (synchronous, streamed)
  B->>A: "scan golang/example on master" (WebSocket)
  A->>L: system prompt + memory digest + tool schemas
  L-->>A: tool call scanRepository(repo, ref)
  A->>A: INSERT scan (queued) · dedupe in-flight
  A->>W: runWorkflow(scanId, waivers)
  A-->>B: "Scan started…" + setState (sidebar)
  end

  rect rgba(128,128,128,0.08)
  note over A,H: Durable Workflow (asynchronous, every step persisted and retried)
  W->>H: resolve ref → commit SHA (404 → non-retryable)
  W->>G: GET /v1/rules (learn policy version, warm container)
  W->>A: cachedScanJson(repo + sha + policy + waivers) (RPC)
  A-->>W: miss (or hit → reportComplete, done)
  W->>G: POST /v1/scans {repo, sha, waivers}
  G->>H: GET tarball (streamed, size-capped)
  G-->>W: report JSON (findings, waived, pass/fail)
  W->>L: summarize redacted digest
  L-->>W: summary → grounding check (fallback: template)
  W->>A: reportComplete(result)
  A->>A: persist report · update state
  A-->>B: summary message (persistMessages) + state
  end
  note over B,A: reportProgress between steps drives the live progress bar
```

## 3. Waiver governance flow

The LLM can only *start* this flow. Code and a human decide its outcome.

```mermaid
flowchart TB
  ask([User asks to waive a rule]) --> llm[Llama 3.3 calls requestWaiver]
  llm --> guard{"Input guard:<br/>expiry ≤ 90 days stated by the user?<br/>(zod + waiverRequestAllowed)"}
  guard -- no --> blocked["Blocked at validation<br/>never shown to the user<br/>model asks for reason + days"]
  guard -- yes --> card["Approval card in the UI<br/>human clicks Approve / Deny"]
  card -- deny --> none[Nothing is created]
  card -- approve --> pol{"Rule waivable in policy?<br/>(default.yaml · waivable: false)"}
  pol -- no --> rej["Rejected: fix the finding<br/>e.g. rotate a leaked secret"]
  pol -- yes --> ledger["Waiver ledger + audit log<br/>Durable Object SQLite · expires ≤ 90 days"]
  ledger --> scan["Next scan: Go engine applies it<br/>re-validates waivability · matches reported as waived<br/>expired waivers stop applying"]
```
