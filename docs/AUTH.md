# Login and sessions

Users log in to hamstor with their Linux system account. The password is checked by PAM; access is limited to members of one group (default `hamstor-admin`). hamstor stores no passwords or password hashes of its own.

## Flow

1. The browser sends `POST /api/auth/login` with `{"username": "...", "password": "..."}` as JSON.
2. hamstor checks that the PAM service file `/etc/pam.d/hamstor` exists. If it does not, the answer is `503` with `{"error":"pam_not_installed"}` (see PAM service file).
3. hamstor checks whether the source IP is blocked (see Brute-force protection). If it is, the answer is `429` with `Retry-After`.
4. PAM checks the password with `pam_authenticate`, then the account with `pam_acct_mgmt` (expired or locked accounts are refused). The PAM service is `hamstor`.
5. hamstor checks that the user is a member of `auth.admin_group`, as primary or supplementary group (system databases via NSS, so LDAP or SSSD groups work too).
6. On success, hamstor creates a session and sets the session cookie. The response contains the user name, the session expiry and a CSRF token.

At most **4 PAM calls run at the same time** (constant `auth.MaxConcurrentPAM`). PAM modules can be slow (`pam_unix` delays failures by about two seconds) and each call blocks a thread; the per-IP limit alone does not bound calls from many sources. A login that finds all four slots busy waits up to 3 seconds for one to free up. If none does, it gets `503` with `Retry-After: 5` and `{"error":"server_busy"}`; the password was not checked, so this does not count as a failed attempt.

Every failure in steps 4 and 5 gets the same answer: `401` with `{"error":"invalid_credentials"}`. A wrong password, an unknown user, a missing group membership and a broken PAM setup look identical to the client, and every failed attempt takes at least two seconds, so the response time does not reveal the reason either.

### Endpoints

| Endpoint | Session needed | Purpose |
|---|---|---|
| `GET /api/health` | no | Status and version |
| `POST /api/auth/login` | no | Log in (JSON body only) |
| `POST /api/auth/logout` | yes, plus CSRF header | End the session |
| `GET /api/auth/me` | yes | User name, session expiry, CSRF token |
| everything else under `/api/` | yes (plus CSRF header for state-changing requests) | Requests without a valid session get `401` |

The SPA itself (HTML, JavaScript, CSS) is served without a session; it shows the login page until the user has logged in.

## Sessions

- The session token is 256 bits from `crypto/rand`. The server keeps only its SHA-256 hash, in memory.
- Cookie `__Host-hamstor_session`: `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/`, no expiry date (removed when the browser closes).
- **Idle timeout:** `auth.session_timeout_minutes` (default 30). Every authenticated request extends the session. The live stream does not extend it, so an open browser tab alone does not keep a session alive. After the next login the page that was open is shown again. It is taken from the URL fragment (`#/pools/tank`), which is accepted only as a local path: a single `/` at the start, no `//`, no scheme, no backslash, also not percent-encoded, and only for known pages. Anything else shows "page not found"; the app never follows it. After signing out, the dashboard is shown.
- **A restart of the service ends all sessions.** Users have to log in again.
- A new login from the same browser replaces its previous session. Logout deletes the session on the server and the cookie in the browser.
- **Group membership is checked again while the session is used.** A successful check is trusted for 60 seconds (constant `auth.GroupRecheckInterval`); the next request after that checks again. If the user is no longer a member of `auth.admin_group`, the account no longer exists, or the group itself is gone, the session is ended and the request gets `401`. So removing a user from the group locks them out within about a minute. A missing group is also logged at WARN; adding the user back does not revive an ended session.

### CSRF protection

State-changing requests (anything other than `GET`, `HEAD` or `OPTIONS`) are protected in several layers:

1. **`SameSite=Strict` session cookie.** Browsers do not send it with requests started by another site.
2. **CSRF token header.** Every state-changing request must send the header `X-hamstor-CSRF` with the CSRF token from the login response (also returned by `/api/auth/me`). The token is per session (256 bits) and compared in constant time. Missing or wrong tokens get `403` with `{"error":"csrf_token_invalid"}`. A custom header cannot be set by a foreign page without a CORS preflight, which hamstor never allows (it sends no CORS headers).
3. **Origin check.** Browsers send `Sec-Fetch-Site` and `Origin` with every `fetch` POST. A request marked `Sec-Fetch-Site: cross-site` or `same-site`, or with an `Origin` other than `https://<Host header>` (including `null`), gets `403` with `{"error":"cross_origin_request"}`, before the token is checked. This also applies to the login (against login CSRF). Clients that send neither header (curl, scripts) pass this check but still need the cookie and the token.
4. **JSON bodies only.** The login, the pool actions (scrub, clear, export) and the import accept only `Content-Type: application/json` (otherwise `415`), which an HTML form cannot send. The import scan (`POST /api/zfs/import/scan`) has no body and changes nothing; layers 1 to 3 apply to it.

Added with the first write actions (step 7a): the Origin check (layer 3) and the JSON requirement for the action endpoints. Before, layers 1 and 2 protected all state-changing requests, and the login required JSON.

## Brute-force protection

- Failed logins are counted per source: the address of the TCP connection (`X-Forwarded-For` and similar headers are ignored). **IPv4 addresses are counted individually; IPv6 addresses are counted per /64 network**, because one IPv6 client usually controls a whole /64 and could otherwise switch addresses after every few attempts. IPv4-mapped IPv6 addresses (`::ffff:192.0.2.1`) count as IPv4.
- After `auth.max_failed_logins` failures (default 5) within `auth.lockout_minutes` (default 15), the source is blocked for `auth.lockout_minutes`. Login attempts from it get `429` with `Retry-After` and are not passed to PAM, even with the correct password.
- A successful login resets the counter of the source. Attempts that are still running count towards the limit, so parallel requests cannot get past it.
- The counters live in memory; a restart clears them.
- The start of a lockout is logged at WARN in the application log (`source_ip`, `blocked` with the address or /64 network, `lockout_minutes`). Individual login attempts are not logged (planned as a future extension).

## PAM service file

hamstor uses the PAM service `hamstor`. The Debian package installs the file [`packaging/pam.d/hamstor`](https://github.com/hamstor-nas/hamstor/blob/main/packaging/pam.d/hamstor) as `/etc/pam.d/hamstor` (as a conffile, so local changes survive updates):

```
@include common-auth
@include common-account
```

So the same rules as for a console login apply (on a default Debian system: `pam_unix` with `/etc/shadow`).

**Without `/etc/pam.d/hamstor`, logins are disabled (fail closed).** PAM would otherwise fall back to `/etc/pam.d/other`, whose rules are not meant for hamstor and may allow more than intended. While the file is missing:

- hamstor logs one ERROR at startup (`logins are disabled until PAM is set up`, naming the file and where to install `packaging/pam.d/hamstor`). If the file disappears while hamstor runs, the next login attempt logs the same ERROR once.
- `POST /api/auth/login` answers `503` with `{"error":"pam_not_installed"}`, and the login page says that the PAM service file is not installed. PAM is not called and the attempt does not count as a failed login.
- The file is checked on every login attempt (one `stat`), so installing it takes effect without a restart; hamstor then logs `PAM is set up, logins are enabled again` at INFO.

Sessions that already exist are not affected. A broken PAM configuration in an existing file is logged at ERROR in the application log (`PAM error ... (check /etc/pam.d/hamstor)`); the client only sees the generic error.

There is no setting that disables PAM, skips the check for the service file or accepts any password.

## Admin group

Only members of `auth.admin_group` (default `hamstor-admin`) may log in. The Debian package creates the group `hamstor-admin` on installation; **no user is added automatically**. Add the accounts that may log in:

```sh
sudo usermod -aG hamstor-admin alice
```

Without the package (e.g. `make run` on a development machine), create the group by hand with `sudo groupadd --system hamstor-admin`. Removing or purging the package leaves the group and its members untouched.

Users created on the page "Users" can never log in, even with a password and as members of this group: the mark in their account blocks it (see [`USERS.md`](USERS.md)). The answer is the same as for a wrong password; the page "Users" shows that the account is blocked.

Group changes take effect at the next login. If the configured group does not exist, every login is denied and each attempt logs one WARN in the application log (`admin group does not exist`).

## Password handling

The password is held in memory only for the PAM call. It is never logged, stored or put into error messages. The copy handed to libpam is wiped (`explicit_bzero`) and freed right after the call. The Go copy (in a `secrets.Secret`) cannot be wiped, because Go strings are immutable; it is released with the request. The login form clears the password field after every attempt.

## Manual test in a Debian VM

Do this in a test VM, not on a production system. hamstor must run as root, because `pam_unix` can only check other users' passwords as root.

```sh
# 1. Build (the PAM file is installed during the test, see below)
make build

# 2. Test users and group
sudo groupadd --system hamstor-admin
sudo useradd --create-home --shell /bin/bash nasadmin
sudo passwd nasadmin                         # e.g. a test password
sudo useradd --create-home --shell /bin/bash outsider
sudo passwd outsider
sudo usermod -aG hamstor-admin nasadmin      # only nasadmin is a member

# 3. Start hamstor
sudo ./bin/hamstor --config-dir /tmp/hamstor-manual/config --state-dir /tmp/hamstor-manual/state
```

Then open `https://<vm-address>:8443` and check:

| Step | Expected |
|---|---|
| Before installing the PAM file: look at the log, then log in as `nasadmin` with the right password | One ERROR `logins are disabled until PAM is set up` at startup; the login page says the PAM service file is not installed (`503`), even with the right password |
| `sudo cp packaging/pam.d/hamstor /etc/pam.d/hamstor`, log in again (no restart) | Status page; INFO `PAM is set up, logins are enabled again` in the log |
| Log in as `nasadmin` with the right password | Status page, "Signed in as nasadmin" in the header |
| Reload the page | Still logged in |
| Sign out | Login page; going back in the browser does not show the status page |
| `nasadmin` with a wrong password | "Sign-in failed …" after about two seconds |
| `outsider` with the right password | The same message (not a member of the group) |
| `nosuchuser` with any password | The same message |
| Five failed attempts in a row, then the right password | "Too many failed attempts. Try again in 15 min."; one WARN `blocking logins from source` in the log |
| Logged in as `nasadmin`: `sudo gpasswd -d nasadmin hamstor-admin`, wait a minute, reload | Login page (session ended by the group re-check) |
| `sudo groupdel hamstor-admin`, log in as `nasadmin` | Generic error; WARN `admin group does not exist` in the log |
| Set `"session_timeout_minutes": 1` in `/tmp/hamstor-manual/config.json`, restart, log in, wait over a minute | The page returns to the login screen |
| Restart hamstor while logged in, then reload | Login page (sessions end with a restart) |

The same checks with `curl`:

```sh
U=https://localhost:8443
curl -k -c jar -H 'Content-Type: application/json' \
  -d '{"username":"nasadmin","password":"<test password>"}' $U/api/auth/login
curl -k -b jar $U/api/auth/me                                   # 200
curl -k -b jar -X POST $U/api/auth/logout                       # 403 (no CSRF header)
curl -k -b jar -X POST -H "X-hamstor-CSRF: <csrf_token>" -H 'Origin: https://evil.example' $U/api/auth/logout   # 403 cross_origin_request
curl -k -b jar -X POST -H "X-hamstor-CSRF: <csrf_token>" $U/api/auth/logout   # 204
curl -k -b jar $U/api/auth/me                                   # 401
```

Finally, check that no password shows up in the log: `sudo journalctl -u hamstor | grep -c '<test password>'` (or the terminal output) must print `0`.
