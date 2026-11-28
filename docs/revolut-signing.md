# Request signing (Ed25519)

Only needed if your API key has a public signing key attached. Without it, leave the variables unset and requests are sent unsigned.

Revolut decides this per key: some products and permissions add a signing-key step when the key is created. **Payment drafts: Write is one of them**, so in production the draft key needs `REVOLUT_WRITE_SIGNING_KEY_PATH`. In **production** every request with such a key must be signed. In the **sandbox** signing is optional ([signing requirements](https://developer.revolut.com/docs/guides/api-console/signing-requirements)).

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

- The five verification vectors Revolut publishes under "Make a request > Verify your signature" (two GETs with and without a query, a GET with a path parameter and two POSTs with bodies) are reproduced byte for byte with Revolut's demo key. See `TestRevolutPublishedVectors`.
- Tests also rebuild the message on a test server from what actually arrived.
- On the sandbox, signed payment-draft requests (GET, POST with a body, DELETE) were accepted and a request with a deliberately wrong signature was rejected as invalid. So the sandbox checks a signature whenever one is sent, although it also accepts unsigned requests.
- **Not verified:** signing against production.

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
