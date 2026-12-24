# Gmail App Password

Gmail uses **Basic auth** with an **App Password** (a 16-character code). Your regular
Google account password will not work — you must generate an app-specific password.

## Prerequisites

You must have **2-Step Verification** enabled on your Google account. If not enabled:

1. Open https://myaccount.google.com/security
2. Under **How you sign in to Google**, enable **2-Step Verification**

## Generating an App Password

1. Open https://myaccount.google.com/apppasswords
2. You may need to sign in and verify your identity
3. Under **Select app**, choose **Mail**
4. Under **Select device**, choose **Other (custom name)** and enter "external-gateway"
5. Click **Generate**
6. A 16-character password will appear (e.g. `xxxx xxxx xxxx xxxx`)
7. **Copy it** — you won't see it again

> **Note:** The app password grants full access to your Gmail account via IMAP/SMTP.
> Treat it like your account password.

## Store in the gateway

Store it without putting it on a command line or in shell history. The script prompts for it hidden, strips the
spaces Google shows and POSTs it to `/admin/secrets`:

```powershell
$workspace = "<ws>"                                   # the workspace whose config has the gmail site
$admin     = "http://127.0.0.1:<port>/admin"          # your workspace's port
$adminTok  = "<admin token>"                          # the admin_token_sha256 token or the machine token; /admin/* always needs one
$headers   = @{ Authorization = "Bearer $adminTok" }

# Check the admin token first.
Invoke-RestMethod -Uri "$admin/secrets/status?workspace=$workspace&check=0" -Headers $headers | Out-Null

$sec  = Read-Host -AsSecureString "Gmail App Password"
$bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
try {
  $pw = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr) -replace '\s', ''
  if ($pw.Length -ne 16) { throw "expected 16 characters, got $($pw.Length)" }
  $json = @{ workspace = $workspace; name = "gmail"; value = $pw } | ConvertTo-Json -Compress
  Invoke-RestMethod -Method Post -Uri "$admin/secrets" -Body $json -ContentType "application/json" -Headers $headers | Out-Null
  Write-Host "stored $workspace/gmail"
} finally {
  [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr)
  Remove-Variable pw, json, sec -ErrorAction SilentlyContinue
}
```

`egw-admin.exe -workspace <ws> -name gmail -token <admin token> -admin http://127.0.0.1:<port>/admin` with no
`-value` reads the password from stdin instead; it trims only the ends, so type it without the inner spaces.

The example catalog ships these ops as `email.*` on a site named `email` (`config.example/operations.yaml`).
The `gmail.*` names used below need a site named `gmail` and the `email.*` op blocks copied as `gmail.*` with
`site: gmail` (as the shipped `hotmail.*` ops do): the part of an op id before the first dot must be a site of
the workspace.

The `user` field in `config.<ws>.yaml` must be set to your full Gmail address
(e.g. `yourname@gmail.com`), and the `gmail` site must not carry `disabled: true`: a disabled site refuses every
`gmail.*` operation (403 `disabled`). Grant `gmail.send` only to roles that may send mail.

## Verify

```powershell
$h = @{ Authorization = "Bearer <admin token>" }
Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:<port>/admin/diag" -Headers $h -ContentType "application/json" `
  -Body '{"workspace":"<ws>","site":"gmail"}'
```

Expected, one object per environment: `{"prod":{"imap_login":"ok","secret_resolved":true,"smtp_login":"ok"}}`.
Gmail uses basic auth, so there are no OAuth refresh fields. `imap_error` / `smtp_error` carry the server's text
(never the password); an `imap_login` failure usually means a wrong or revoked App Password (see Known issues).
Diag ignores `disabled: true`, so a passing diag does not prove the site is enabled: call `gmail.list_mailboxes`
with an agent token for that.

## Known issues

- App passwords may stop working if you change your Google account password or
  revoke the app. Generate a new one if IMAP login fails.
- Gmail IMAP must be enabled: https://mail.google.com → Settings → Forwarding and
  POP/IMAP → **Enable IMAP**.
- `gmail.search` `criteria` is not IMAP search syntax: it is a case-insensitive substring matched against the
  subject, From and Sender of the mailbox's newest 50 messages (`internal/connectors/email`, `searchEntry`).
  `ALL` or `UNSEEN` therefore match nothing unless a subject or address contains that text; leave it empty for
  the newest 50.
- `gmail.search` / `hotmail.search` `text` (EG0105) is the server-side search: the mail server runs one IMAP
  `SEARCH TEXT "<text>"` (header or body) ANDed with `since`/`before`, and the newest 200 matches are listed
  (`criteria` then still filters those rows by subject/From). Matching is the server's: RFC 3501 says a
  case-insensitive substring, but Gmail and Outlook use their own search index (word/token matching; see the
  live notes below). Refused before connecting: an empty or whitespace-only value, over 200 bytes, invalid UTF-8,
  or any control character (CR, LF, TAB, ...); `"` and `\` are fine, non-ASCII is sent as UTF-8. A server that
  refuses the SEARCH is an op error, never an empty list. Read-only: the mailbox is opened with EXAMINE.
  Observed live (2026-12-18): Gmail found `text="43,99"` in receipt bodies but `text="43.99"` matched none of
  them, so search the amount in the form the mail writes it; non-ASCII (`zamówienie`) works. Outlook matched a
  body word case-insensitively inside a quoted-printable body.

## Email policy (whitelist/blacklist)

The gateway enforces workspace-level email policies to restrict access to specific
mailboxes and senders. The policy is defined in `config.<ws>.yaml` under `workspaces.<ws>.policy`:

```yaml
    policy:
      email_allowed_senders:
        - "*@company.com"       # allow emails from anyone at company.com
      email_allowed_mailboxes:
        - "INBOX"
        - "Praca"
        - "?Gmail?/*"           # glob: all [Gmail] sub-mailboxes (see "Pattern matching" for the ?)
      email_denied_senders:
        - "*@spam-domain.com"   # hard block (takes precedence over allowed)
      email_denied_mailboxes:
        - "[Gmail]/Spam"        # hard block (takes precedence over allowed)
```

### How it works

| Rule | Effect |
|------|--------|
| `email_allowed_senders` | Whitelist of sender addresses. Empty = allow all. Affects `read` and `search` results and the recipient of `send`. |
| `email_allowed_mailboxes` | Whitelist of mailbox names. Empty = allow all. Affects `list_mailboxes`, `search`, `read`. |
| `email_denied_senders` | **Hard blacklist** — takes precedence over `allowed_senders`. Affects `send`, `read`, `search`. |
| `email_denied_mailboxes` | **Hard blacklist** — takes precedence over `allowed_mailboxes`. Affects `list_mailboxes`, `search`, `read`. |

### Pattern matching

- Exact match: `"INBOX"` matches only INBOX
- Glob: `"*@company.com"` matches any address at company.com
- A pattern with `*` or `?` is a Go `filepath.Match` pattern, in which `[...]` is a character class. So
  `"[Gmail]/*"` does **not** match `[Gmail]/Spam` (it matches one of the letters g, m, a, i, l followed by `/`):
  as an allow entry it lets nothing through, as a deny entry it blocks nothing. Write `"?Gmail?/*"` for all
  Gmail system folders, or list them by exact name
- A pattern without `*` or `?` is compared as a whole, so `"[Gmail]/Spam"` matches that mailbox
- Case-insensitive: `"inbox"` matches `"INBOX"`
- Denied patterns always win over allowed patterns

### Enforcement

- `list_mailboxes`: returns only allowed + non-denied mailboxes
- `search`: rejects denied mailboxes; filters out denied senders from results
- `read`: rejects denied mailboxes; denies messages from denied senders
- `send`: rejects recipients matching denied patterns or not matching allowed patterns
