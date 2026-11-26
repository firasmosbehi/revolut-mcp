# Request signing (Ed25519)

Only needed if your API key has a public signing key attached. Without it, leave the variables unset and requests are sent unsigned.

## Message construction

Copied from https://developer.revolut.com/docs/guides/api-console/make-a-request ("Make a request > How it works > Message construction"), retrieved 2026-11-26 through the Context7 documentation index.

> To generate the `Revolut-Api-Signature` header, you sign a message string constructed from your request data.
> The string is a concatenation of the following values, in this specific order:

| # | Component | Notes | Example |
|---|---|---|---|
| 1 | **Timestamp** | Same value as the `Revolut-Api-Timestamp` header | `1783616701644` |
| 2 | **HTTP method** | Uppercase | `GET` |
| 3 | **Request path** | Starting from `/api`, including any path parameters | `/api/1.0/team-members` |
| 4 | **Query string** _(if present)_ | Without the `?` prefix _(empty string if none)_ | `limit=10` |
| 5 | **Request body** _(if present)_ | Minified JSON _(empty string if none)_ | `{"name":"John"}` |

The signature is the Ed25519 signature of that string, Base64 encoded. The server signs the exact path, query and body bytes it sends, with a fresh millisecond timestamp on every attempt.

## What has been verified

- Tests pin the message layout and rebuild it on a test server from what actually arrived.
- The pinned signature in `signing_test.go` was computed independently with Node's `crypto` module from a fixed test seed.
- **Not verified:** that Revolut accepts it. Revolut publishes no worked example with a signature, and nothing has been run against the sandbox with signing on.

## Setup

**Adding a signing key to an API key is permanent: Revolut says it cannot be removed.** After that, every request with that key must be signed.

1. Generate a key pair (OpenSSL 3 or later; the LibreSSL that ships with macOS cannot do Ed25519):

   ```sh
   openssl genpkey -algorithm ed25519 -out private.pem && openssl pkey -in private.pem -pubout -out public.pem
   ```

2. In the Revolut Business API console, upload `public.pem` to the API key.
3. Keep `private.pem` where only you can read it: `chmod 600 private.pem`, in a directory that is not group or world writable. It must be a regular file (no symlink) owned by you. Never commit it.

Signing keys belong to one API key, so the two keys are configured separately and neither falls back to the other:

| Variable | Signs requests made with |
| --- | --- |
| `REVOLUT_SIGNING_KEY_PATH` | `REVOLUT_API_KEY` |
| `REVOLUT_WRITE_SIGNING_KEY_PATH` | `REVOLUT_WRITE_API_KEY` (only read when payment drafts are enabled) |

A path that is set but cannot be loaded stops startup.

The private key is a secret in a file, not in the OS keychain. Anything running as your user can read it, like the other secrets this server uses.
