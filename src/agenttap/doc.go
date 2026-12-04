// Package agenttap reads what an agent and its model provider say to each other: the
// request an agent sends (model, tools offered, context spent) and the reply that comes
// back, streamed or whole, in the three wire formats agents use (Anthropic Messages,
// OpenAI Responses, Chat Completions, which xAI and local servers speak too).
//
// It does no I/O. The agent tap's gateway tees each body through a Decoder and a Request
// and keeps the Turn they produce. Both read JSON in place and reuse their buffers, so a
// decoder reused across replies does not allocate. Text is counted, never kept: a turn
// holds the model, the stop reason, an error, token counts, tool calls and byte counts.
package agenttap
