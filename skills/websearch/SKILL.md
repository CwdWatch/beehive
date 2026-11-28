---
name: websearch
description: Search the web with the provider chosen in /settings (Serper, You.com Eco, ChatGPT, Claude, or DeepSeek). Returns source-linked results and uses ChatGPT as a fallback when available.
---

# Web Search

Search the web with the provider chosen in `/settings` → **Agents** → **Web search provider**:
Serper (Google results, the default), You.com Eco Search, ChatGPT, Claude, or DeepSeek.

## Setup

For Claude, sign in to Anthropic with OAuth through `/login` in Beehive. An Anthropic API key is not used.
For ChatGPT, sign in to ChatGPT through `/login` in Beehive. No API key is needed.
For DeepSeek, add a DeepSeek API key for the DeepSeek provider (`/login` in the TUI, or Providers on the web home page); search uses the same key.
If Claude is unavailable or its search fails, or Serper or You.com Eco has no
configured key or its search fails, the skill tries ChatGPT once using that
login. If the fallback cannot run or fails, the skill reports the original
provider's error or setup instructions.

To set up Serper or You.com Eco, get a free API key (Serper: https://serper.dev,
You.com Eco: https://you.com/platform), then run `/mcp` and choose
**Serper (web search)** or **You.com Eco (web search)** to paste it.
Beehive makes the saved key available to this skill automatically.
If the skill reports a missing key, walk the user through these steps;
don't ask them to set environment variables.

Optional overrides (environment variables):

- `BEEHIVE_WEBSEARCH_TIMEOUT` - timeout in seconds per provider attempt (default 45). In a Beehive kernel, the default Claude, Serper, or Eco attempt is capped at 20 seconds to leave time for the fallback.
- `BEEHIVE_WEBSEARCH_NUM_RESULTS` - requested number of results (default 5; You.com Eco returns at most 10).

## Usage

Call the prepared `websearch` import directly in the Python kernel:

```python
print(await websearch("latest Beehive release"))
```
