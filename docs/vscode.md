# Use LuaScript in VS Code

VS Code can start `luascript lsp` for the Lua files in one workspace. The
server checks the text as you type, including unsaved changes. It never runs
your script. The default configuration uses the LuaScript sandbox.

## Connect the editor

1. [Install LuaScript](../README.md#install).

2. In desktop VS Code, install
   [Generic LSP Client (v2)](https://marketplace.visualstudio.com/items?itemName=zsol.vscode-glspc)
   (`zsol.vscode-glspc`). Open the folder containing your scripts. If another
   extension runs a Lua language server, use **Disable (Workspace)** on that
   extension to avoid duplicate diagnostics and completions.

3. Run **Preferences: Open Workspace Settings (JSON)** from the Command
   Palette. Merge these settings into the top-level object in
   `.vscode/settings.json`. Only use this setup in a folder you trust,
   since the extension runs the command configured by the workspace.

   ```json
   {
     "glspc.server.command": "luascript",
     "glspc.server.commandArguments": ["lsp"],
     "glspc.server.languageId": ["lua"]
   }
   ```

4. Save the settings and open a `.lua` file. Check that the language mode in
   the status bar is **Lua**. The extension starts the server and connects to
   its standard input and output. You can leave the terminal closed.

## Check that it works

Put this typo in `test.lua` and open **View → Problems**.

```lua
local n = math.flor(2.7)
return n
```

Look for an `unknown-member` diagnostic from `luascript`. Put the cursor on
`flor`, run **Quick Fix** and choose **Change "flor" to "floor"**. The
diagnostic should disappear before you save. To check completion, delete
`floor` and run **Trigger Suggest** with the cursor just after `math.`.

## Try a host profile

Save the [sample profile](../pkg/analysis/examples/profile.json) as
`profile.json` in the root of your scripts folder. It defines the host API.
Update the `glspc` settings below, keeping any absolute executable path you
set earlier. The [default context](../README.md#host-profiles-and-document-contexts)
supplies the same labels and conditions to all Lua files in this window.

```json
{
  "glspc.server.command": "luascript",
  "glspc.server.commandArguments": ["lsp", "--profile", "profile.json"],
  "glspc.server.languageId": ["lua"],
  "glspc.server.initializationOptions": {
    "defaultContext": {
      "schema_version": 1,
      "conditions": {"kind": "npc", "level": 3},
      "symbols": {"items": [{"name": "pelt", "detail": "Wolf Pelt"}]}
    }
  }
}
```

Try this hook in a `.lua` file. Hover over `take` to see the method signature
and description. Delete `pelt` and trigger suggestions after `items.` to see
`pelt` with the description **Wolf Pelt**.

```lua
local npc = {}
function npc.on_option_chosen(ctx, option)
    ctx.player.bag:take(items.pelt, 1)
    return pages.end_conversation
end
return npc
```

For your own project, replace the profile path and supply matching context
values. The CLI reads the profile once at startup. After changing the profile
file, run **Generic LSP Client: Restart server**. A client that needs
different labels for each open script can send
[`luascript/setDocumentContext`](../README.md#language-server) per document.

## Troubleshooting

Open **View → Output** and select **Generic LSP Client** to see startup errors.

- **`spawn luascript ENOENT`** — Set `glspc.server.command` to the absolute
  path of the executable. Keep `lsp` and its arguments in `commandArguments`.
  On Windows, use a JSON path such as `"C:/tools/luascript.exe"`.
- **Profile initialization fails** — Check the path and the reported JSON
  field. Use an absolute path when the profile is outside the workspace.
  Put the context object directly under `defaultContext`. The `lsp` command
  accepts `--profile` only.
