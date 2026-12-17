# Clients

Anything that can send an HTTP request can upload to tibi. Every client
needs the server URL and an API token:

```sh
tibi admin token create --name laptop --scopes upload,delete,read_private
```

Give each client its own token (and only the scopes it needs) so you can
revoke one without touching the others. With
[several users](DEPLOY.md#several-users) add `--user NAME`; every client
then shows and changes that user's items only.

## The tibi CLI

```sh
tibi login                     # server URL + token, saved to ~/.config/tibi/config.toml
tibi up photo.png notes.txt    # one URL per line, copied to the clipboard
cat log.txt | tibi             # stdin
tibi paste -l python           # $EDITOR, then a highlighted paste
tibi clip                      # whatever is on the clipboard (image first)
tibi up --album *.jpg          # one collection
tibi up --source-url https://example.com/post/1 chart.png   # remember where it came from
tibi ls · tibi search WORDS · tibi rm ID · tibi share ID --ttl 1d
```

`--encrypt` encrypts on your machine before uploading (`paste`, `up`,
`clip`): the server stores only ciphertext, and the printed link carries
the key after `#k=` — anyone with the whole link can read it, nobody
without it (including the server) can. Add `--password` to also require a
password (asked twice; `TIBI_E2E_PASSWORD` for scripts). The page decrypts
in the browser; the file name stays inside the encryption.

```sh
cat .env | tibi paste --encrypt -e 1d     # → https://tibi.example.com/aZ3k9QxP#k=…
tibi up --encrypt --password contract.pdf
```

Every client records where an item came from when it knows (`source_url`):
the Chrome extension the image's address or the page, the upload page the
address of an image dragged or copied from another page, Android the link a
browser shares along, the CLI `--source-url`. Only you see it — the API
returns it to the token that uploaded the item and to your `read_private`
tokens, Recent items shows it, `tibi info` prints it — never the shared page.
It is stored unencrypted, so `--encrypt` refuses it.

Files over 20 MiB go up in resumable chunks with a progress line. If the
upload is interrupted (network, Ctrl-C, laptop lid), run the same command
again: it continues where it stopped instead of starting over.

`tibi help` lists everything. Common flags: `-e 7d` expiry, `-p` private,
`--burn`, `--md` (print Markdown), `--raw` (print the direct URL).

## curl

```sh
TOKEN=tibi_…
# raw body (options as query parameters or X-Tibi-* headers)
curl -H "Authorization: Bearer $TOKEN" --data-binary @shot.png \
     "https://tibi.example.com/api/v1/items?filename=shot.png&expires=7d"
# multipart, several files into one collection
curl -H "Authorization: Bearer $TOKEN" -F file=@a.png -F file=@b.png \
     -F collection=new https://tibi.example.com/api/v1/items
```

The response is JSON: `url` (page), `raw_url` (direct link to embed),
`markdown`, `download_url`. The full API is in `docs/API.md`.

For big files or flaky networks use the resumable endpoint
`/api/v1/uploads/` with any [tus](https://tus.io/implementations) client
(`tus-js-client`, `tus-android-client`, `tuspy`, …): send the token as
`Authorization: Bearer …` and options as `Upload-Metadata` (`filename`,
`title`, `expires`, …).

## Web page

Open `https://tibi.example.com/upload`, paste a token once, then drag files,
pick them, or press Ctrl+V to paste a screenshot or text. `/recent` lists,
searches and bulk-deletes your items.

## Chrome extension

`extensions/chrome/` (Manifest V3, Chrome/Edge ≥ 116):

- right-click an image → **Upload image to tibi**;
- select text → **Paste selection to tibi** (line breaks kept, titled with
  the page);
- right-click a page → **Upload screenshot of this page to tibi** (the
  visible area);
- the toolbar popup shows recent items as preview cards (image thumbnail,
  start of the text) with Copy buttons, loading more as you scroll.

The link is copied and shown in a toast at the bottom right of the page
(clickable, with a Copy button; it stays while the pointer is on it), and in
a desktop notification — the toast is what you see when the desktop is in
do-not-disturb. Errors show there too. Uploads carry
`source=chrome` and `source_url` (the image's address, or the page for text
and screenshots); files over 20 MiB use tus.

Install: `chrome://extensions` → Developer mode → **Load unpacked** →
choose `extensions/chrome`. In the options page enter the server URL and a
token (`tibi admin token create --name chrome --scopes upload`), then add
the extension's origin, shown there, to the server's
[`cors_origins`](DEPLOY.md#browser-clients-on-other-origins-cors_origins)
and restart tibi.

Images on other sites usually need access to that site: the extension asks
the first time, or allow all sites once in its options.

## Android

`android/` (Android 8+): share photos, videos, files or text from any app
to **Upload to tibi**. The upload runs in the background (WorkManager +
tus): it waits out a lost network or airplane mode and continues where it
stopped. A small dialog shows the progress and then the link, with
**Open**, **Copy** and **Share** (hide it any time; the upload continues);
the link is also copied, a notification offers **Copy** and **Share**, and
the app's main screen keeps a list of recent links. Several items shared at once become one
collection. A Quick Settings tile, **Upload screenshot**, sends the newest
screenshot. HEIC photos are converted by the server. Uploads carry
`source=android`, and `source_url` when the share brings a link (a browser
sharing an image or a page).

Build and install (JDK 17+ and the Android SDK; or take the APK artifact
of a CI run):

```sh
cd android && ./gradlew installDebug
```

Open the app, enter the server URL and a token
(`tibi admin token create --name android --scopes upload`), tap **Save and
test**, and allow notifications. Allow access to screenshots if you want
the tile. Plain `http://` servers work (for a LAN); use HTTPS otherwise.

`android/scripts/emulator-test.sh` is the acceptance test on an emulator
(also run in CI).

## ACDSeeN (desktop image viewer)

ACDSeeN, a remake of the 1996 ACDSee
browser/viewer, has **Upload to tibi** (`Ctrl+Shift+U`, File and
right-click menus) once the tibi CLI is logged in on the machine — it reads
`~/.config/tibi/config.toml` (or `TIBI_SERVER` / `TIBI_TOKEN`), so there is
nothing to configure in the viewer. One image → its link, several → one
collection; the link goes to the clipboard. Uploads carry `source=acdseen`,
so `GET /api/v1/items?source=acdseen` lists everything sent from it.

## ShareX (Windows)

1. Edit `integrations/sharex/tibi.sxcu`: set `RequestURL` to your server and
   the `Authorization` header to `Bearer <token>`.
2. Double-click the file (or ShareX → Destinations → Custom uploader
   settings → Import → From file).
3. Destinations → Image uploader / Text uploader / File uploader → Custom
   … → tibi.

ShareX then copies the direct link (`{json:raw_url}`); change `URL` to
`{json:url}` for the page link instead.

## Flameshot (Linux)

`integrations/flameshot/tibi-shot` captures a region with Flameshot,
uploads it with the CLI (which must be logged in), copies the link and
shows a notification:

```sh
install -m 755 integrations/flameshot/tibi-shot ~/.local/bin/
# then bind "tibi-shot" to PrintScreen in your desktop's keyboard settings
tibi-shot --md        # extra flags go to `tibi up`
```

## PicGo / PicList

`integrations/picgo-plugin` is the `picgo-plugin-tibi` uploader. It returns
the direct image link, so Typora and other Markdown editors that use PicGo
insert `![](https://tibi.example.com/aZ3k9QxP.png)`.

```sh
picgo install /path/to/tibi/integrations/picgo-plugin
picgo set uploader tibi        # server URL, token, optional expiry
picgo use uploader tibi
```

In the PicGo or PicList app, install the plugin from that folder and fill
in the same settings.

## AI agents (MCP)

`tibi mcp` is a [Model Context Protocol](https://modelcontextprotocol.io)
server on stdio. It uses the same server and token as the CLI (`tibi login`,
or `TIBI_SERVER` / `TIBI_TOKEN`), so log in once first. Agents get these
tools:

| tool | does |
|---|---|
| `upload_file(path, title?, expires?, private?, source_url?)` | upload a local file, return its URL (and Markdown for images) |
| `paste_text(text, lang?, title?, expires?, private?, source_url?, encrypt?)` | publish text or code as a highlighted paste; `encrypt` makes it end-to-end encrypted |
| `list_items(limit?, kind?)` | recent uploads |
| `search_items(query)` | full-text search |
| `delete_item(id)` | delete by ID or URL; only with `--allow-delete` |

Because an agent can be talked into things by what it reads, `tibi mcp`
limits it (see [SECURITY.md](SECURITY.md#ai-agents-mcp)):

- `upload_file` reads only files under the directory the client started it
  in (not when that is your home directory), the temp directory, and
  directories you add with `--allow-dir DIR` (repeatable) or
  `TIBI_MCP_ALLOW_DIRS`. Keys, credentials, hidden files and anything
  under `~/.ssh`, `~/.config` and similar are always refused.
- Items expire after 7 days unless the agent asks for another expiry;
  change the default with `--default-expires 30d` (or `never`).
- `delete_item` is offered only with `--allow-delete`.

Uploads are tagged `source=mcp`. Failures (bad token, file too large,
server down) come back as tool errors the agent can read and act on.

**Claude Code**

```sh
claude mcp add tibi -- tibi mcp            # this project
claude mcp add --scope user tibi -- tibi mcp   # all projects
```

Then ask, for example, "share this diff as a paste" or "upload
coverage.html and give me the link".

**Claude Desktop, Cursor, and other clients** take a JSON entry like:

```json
{
  "mcpServers": {
    "tibi": { "command": "tibi", "args": ["mcp"] }
  }
}
```

Add `"env": {"TIBI_SERVER": "https://tibi.example.com", "TIBI_TOKEN": "tibi_…"}`
if the client does not see your CLI login. Give agents a token of their own
with only the scopes they need (`upload`, plus `delete` with
`--allow-delete`); `tibi mcp` warns on stderr when its token has more.
Flags go after `mcp`, e.g. `"args": ["mcp", "--allow-dir", "/srv/reports"]`.
