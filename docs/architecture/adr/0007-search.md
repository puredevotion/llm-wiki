# ADR 0007: Search is keyword-first; the caller is the semantic layer

Status: accepted

## Context

Search was a hybrid of SQLite FTS5 and OpenAI embeddings. In production there is
no OpenAI key, and the pod cannot run `claude -p`, so the semantic half always
failed and surfaced as `hybrid search failed: keyword(...), semantic(openai api
key is required)`. Raw user text was also passed to FTS5 `MATCH`, so quotes,
hyphens, colons or `AND`/`NEAR` in a question produced syntax errors.

## Decision

1. **The calling model is the semantic layer.** The Claude in the user's `/kb`
   session expands a question into synonyms, runs several short searches,
   merges the hits and judges relevance from snippets. The tool description,
   the MCP server instructions and `agent-clients/claude-code/kb.md` tell it to
   do this ("expand and retry").
2. **No server-side LLM.** No query rewriting, reranking or answer synthesis on
   the server. It would need a key and egress the deployment does not have, and
   the caller already does it better with the user's context.
3. **Embeddings are an optional extra.** With `OPENAI_API_KEY` unset the
   embeddings client is a nil interface: ingestion, sync and search skip it
   silently (no errors, no log lines). With a key, semantic neighbours of
   zettels are blended into the keyword score and the response `mode` becomes
   `hybrid`. A semantic failure can never fail a search; only a keyword failure
   with no semantic hits is an error. Response `mode` is `keyword` by default.
4. **Keyword search is the product, so it must be forgiving.**
   - `domain.ParseSearchTerms` splits on anything that is not a letter or digit,
     lower-cases, drops English/Dutch stop words (unless nothing else is left),
     dedupes, caps at 12 terms. `domain.FTSMatchOR` quotes every term and adds
     `*` prefix matching on terms of 4+ characters. User text never reaches
     `MATCH` raw, so FTS syntax cannot error.
   - Terms are OR-ed and ranked with `bm25` (title weighted 6x body). The final
     score is `0.5 * term coverage + 0.5 * bm25 / best bm25`, in (0, 1], so a
     document matching more of the question ranks above one matching a single
     word, while a natural-language question still matches.
   - Migration `000008_fts_porter.sql` rebuilds `zettels_fts` with
     `tokenize='porter unicode61 remove_diacritics 2'` (deploying matches
     deployed, cafe matches café), repopulates it from `zettels` with FTS5
     `rebuild`, and recreates the sync triggers unchanged. The index is an
     external-content table, so the rebuild loses nothing.
   - Topics, sources and events are small, so they are matched with `LIKE` on
     each term and a crude stem (title/name/description/body/uri), scored by
     term coverage plus a title hit. Each hit carries a `kind`
     (`zettel`, `topic`, `source`, `event`). Known limit: `LIKE` does not fold
     diacritics, only zettels do.
   - Snippets are built in Go (`domain.MakeSnippet`): about 200 runes around the
     first match, cut on rune boundaries, matches wrapped in `[ ]`, `...` at cut
     ends.

## Interfaces

- MCP `kb.search {query, limit?, kinds?}` returns `{mode, results[{id, kind,
  title, snippet, lifecycle, score}]}` ordered by score.
- REST `GET /api/v1/search?q=&limit=&kinds=&lifecycle=` returns the same result
  objects as a bare array (compatible with the previous shape; `kind` added) and
  reports the mode in the `X-Search-Mode` header.

## Consequences

- Recall depends on the caller trying several queries; this is stated in the
  tool contract.
- Re-enabling embeddings later needs only `OPENAI_API_KEY`; existing vector
  code and tests are unchanged.
- Switching FTS tokenizers requires a migration like 000008 (drop, create,
  rebuild, recreate triggers).
