---
name: sync-upstream
description: Sync updates from upstream router-for-me/EasyCLIProxyAPI into this fork, resolving conflicts while preserving fork-specific Dockerfile and ecpa-acp customizations. Use when the user asks to sync, pull, or merge upstream updates.
---

Sync `upstream/main` (`router-for-me/EasyCLIProxyAPI`) into this fork's `main` branch without losing fork customizations.

## Steps

1. **Pre-flight & Fetch**
   - Verify `git status --short` is clean (if dirty, stop and ask the user before merging).
   - Ensure the `upstream` remote exists:
     ```sh
     git remote get-url upstream >/dev/null 2>&1 || git remote add upstream https://github.com/router-for-me/EasyCLIProxyAPI.git
     git fetch upstream
     ```
   - Inspect incoming commits with `git log HEAD..upstream/main --oneline`. If empty, report that the fork is already up to date and stop.

2. **Merge `upstream/main`**
   - Run `git merge upstream/main --no-edit`.

3. **Resolve Conflicts (Preserve Fork Invariants)**
   - Before resolving any conflict, run `git log upstream/main..HEAD --oneline` (excluding merge commits) to see all fork-specific commits—including any added after this skill was written—so none of them are accidentally overwritten.
   - If conflicts occur, resolve them by keeping **both** upstream fixes and the fork invariants listed below:
     - **`Dockerfile`**: preserve fork's Node 22 base image and custom theme/build adjustments.
     - **`src-tauri/crates/ecpa-acp/src/rpc.rs`**:
       - Keep `BRIDGE_AGENT_NAME` (`"ecpa-bridge"`), `BRIDGE_AGENT_MD` (`disabledTools`), `ensure_bridge_agent(profile)` in `Client::spawn`, and `--agent ecpa-bridge` in `command_with_args`.
       - Keep `matches_api_tool` (stripping `"Run "` prefix and matching `api_client/` / `api_client__` / `api_client:` / `api_client.` / `mcp_api_client_` / `mcp__api_client__` with empty or separator tail) and `matches_api_tool_call` (checking both `args` and `rawInput` for `call_mcp_tool`).
       - Keep `reject_once` selection for disallowed tools in an active `session/prompt` (falling back to `"cancelled"` only if `reject_once` is unavailable), plus `eprintln!("ACP permission: ...")` logging, while preserving upstream's `cancelled_permission` tracking.
     - **`src-tauri/crates/ecpa-acp/src/agent.rs`**:
       - Keep upstream's `client.cancelled_permission()` / `PermissionDeniedByBridge` handling and combine the `api_client` MCP instruction so it covers both `mcp_api_client_X` and `call_mcp_tool` while explicitly forbidding built-in Antigravity tools.
     - **`src-tauri/crates/ecpa-acp/src/rpc/tests.rs`**:
       - Keep all upstream tests and all fork tests (`disallowed_tool_in_active_prompt_selects_reject_once_instead_of_cancelling`, `bridge_agent_file_and_flag_are_configured_for_acp_sessions`, `matches_api_tool_call_handles_prefixes_arguments_and_mcp_wrapper`). If an upstream test expects `"cancelled"` on a disallowed tool that has a `reject_once` option, align that assertion to `{"outcome":"selected","optionId":"deny"}`.

4. **Verify**
   - Run `git diff --check` and confirm no conflict markers or whitespace errors remain.
   - Run:
     ```sh
     cargo test --manifest-path src-tauri/Cargo.toml -p ecpa-acp -- rpc::tests
     ```
   - All `rpc::tests` must pass (0 failures).

5. **Finalize**
   - Stage all resolved files and complete the merge commit (`git commit --no-edit` if in a merge).
   - Push to `origin main` (if requested or standard for the sync), verify `git status --short` is clean, report the merged upstream commits/version, and remind the user to redeploy `oxygate-router-mybkdn` in Dokploy.
