# Connect a Linear workspace to Grid or HexoKit

> [!WARNING]
> **You don’t need to create an OAuth app for each Linear workspace.** Grid and HexoKit share a built-in public app. Leave **Custom OAuth app** blank and [connect in the app](#connect-in-the-app) or [sign in from a terminal](#connect-from-a-terminal). Authorize each workspace separately. Your workspace may require [admin approval](https://linear.app/docs/third-party-application-approvals).
>
> [Register your own app](#register-your-own-linear-app) only if your organization requires a separate registration.

Choose the machine where your plans will run. In Grid.app, select that host before opening Settings. For the CLI, run the login command on that machine as the user who runs the service. For example, to run plans on a Linux VM from your Mac, select the VM in Grid.app or SSH into the VM. You can approve the request in your Mac's browser.

## Connect in the app

1. Open **Settings → Hosts → Connections → Linear accounts**. You can also search for **Settings: Linear** in the command palette.
2. For the built-in app, leave **Custom OAuth app** blank. For your own registration, expand it, enter the **Client ID** and **Redirect URI** from the [setup below](#register-your-own-linear-app), then choose **Apply custom app**.
3. Click **Connect with Linear (OAuth)**. If the browser does not open, click **Open Linear authorization**.
4. Check the workspace and account on Linear’s consent screen. The shared app may appear as **HexoKit** when connecting Grid. Review the requested read and write access, then approve.
5. On the shll.ai page, click **Copy callback URL**. Return to the same Settings panel, paste it into **Paste the callback URL or authorization code**, and click **Complete OAuth**.
6. Confirm the intended workspace appears under **Linear accounts** with an OAuth badge. Repeat for each additional workspace.

Treat the returned URL and code as sensitive. Paste them only into the app or terminal where you started this login. Keep them out of screenshots, chat and issue comments.

## Connect from a terminal

Choose the command for the product you're connecting. The two products share the app registration and keep their sign-ins separately.

| Action | Grid | HexoKit |
|---|---|---|
| Sign in | `grid plan auth login` | `xk plan auth login` |
| Sign in over SSH | `grid plan auth login --no-browser` | `xk plan auth login --no-browser` |
| Verify access with Linear | `grid plan auth status --verify` | `xk plan auth status --verify` |
| Show accessible projects | `grid plan list --all` | `xk plan list --all` |

Open the printed authorization URL in your browser, approve the intended workspace, click **Copy callback URL**, then paste it into the waiting terminal and press Enter. The default flow works over SSH without port forwarding. To allow more time, add `--timeout 10m` to the login command.

## Register your own Linear app

**Optional setup for administrators.** If you already have a public app, reuse its client ID when [connecting another workspace](#connect-in-the-app). You need [Linear workspace admin access](https://linear.app/docs/api-and-webhooks) to create a new app.

1. In the workspace that will own the app, open **Settings → Administration → API → OAuth applications** and start a new application. Alternatively, [open Linear’s prefilled registration form](https://linear.app/settings/api/applications/new?distribution=private&oauth.client_name=Grid%20and%20HexoKit&display.description=Connect%20Grid%20and%20HexoKit%20to%20Linear%20for%20Plan%20Machine%20and%20issue%20workflows.&oauth.redirect_uris=https%3A%2F%2Fshll.ai%2Foauth%2Flinear%2Fcallback%2F&oauth.grant_types=authorization_code&webhook.enabled=false). It starts private. Check the selected workspace before saving.
2. Fill in your own developer details and review the fields below. Copy this redirect URI exactly, **including the trailing slash**.

   ```text
   https://shll.ai/oauth/linear/callback/
   ```

| Linear field | What to enter |
|---|---|
| Application icon | A square icon at least 256 × 256 px if you supply one. |
| Application name | A recognizable name for the consent screen, such as `Grid and HexoKit`. |
| Developer name | Your name or your organization’s name. |
| Developer URL | Your homepage or documentation URL. Required for public apps. |
| Description | `Connect Grid and HexoKit to Linear for Plan Machine and issue workflows.` |
| Redirect URIs | `https://shll.ai/oauth/linear/callback/` on its own line. This is the fixed address, without any login parameters. |
| GitHub username | Leave blank. Sign-in acts as the authorizing user. |
| Public | Leave off for one workspace. Turn on if other Linear workspaces must be able to install this registration, as in the shared app below. |
| Client credentials | Off. Both clients use [authorization code with PKCE](https://linear.app/developers/oauth-2-0-authentication). |
| Webhooks | Off. This connection needs no webhook endpoint. |

<details>
<summary>See the shared HexoKit app settings in Linear</summary>

The shared registration uses shll.ai’s developer details and enables **Public** to support multiple workspaces. Use your own details for a private registration.

![Linear application form for HexoKit with the shll.ai redirect URI, Public enabled, and Client credentials and Webhooks disabled](assets/linear-oauth-application.png)

</details>

### Use your client ID

1. Create or save the application. Open its details and copy the **Client ID**. Keep the client secret private. Neither Grid nor HexoKit needs it.
2. [Connect in the app](#connect-in-the-app) using the client ID and redirect URI, or run one of these commands on the target host. Replace `YOUR_CLIENT_ID` with the ID you copied.

   ```bash
   grid plan auth login --client-id YOUR_CLIENT_ID --redirect-uri https://shll.ai/oauth/linear/callback/
   ```

   ```bash
   xk plan auth login --client-id YOUR_CLIENT_ID --redirect-uri https://shll.ai/oauth/linear/callback/
   ```

The fixed URI is what you register in Linear. The **callback URL** you paste during sign-in is different each time and includes the authorization response. Use **Copy callback URL** on the confirmation page.

## Verify the workspace and link a project

Connecting authorizes access. Linking a project makes it appear in the Plans list. Click **+** next to **Plans** in the sidebar or **Link plan…** in an empty list. Find the project, check its workspace and select **+ Link**. This applies the `plan` project label in Linear. Scheduling work is a separate step.

If you have several accounts, use the workspace slug shown by `plan auth status`. For example, if the slug is `acme`, run these commands on the Grid host. The first checks the local credentials. The second queries the selected Grid server, so check your CLI host selection if they disagree. For HexoKit, substitute `xk` for `grid`.

```bash
grid plan auth status --verify --account acme
grid plan list --all --account acme
```

## Troubleshooting

| Symptom | What to check |
|---|---|
| Linear asks for approval | Follow the [workspace approval process](https://linear.app/docs/third-party-application-approvals), then start a fresh login. For a private app, select the workspace that owns it. |
| Redirect URI mismatch | Check the client ID and exact registered URI, including the trailing slash. Omit `--port` for the shll.ai flow. Check for overrides in `LINEAR_OAUTH_CLIENT_ID` and `LINEAR_OAUTH_REDIRECT_URI`. |
| Login expired or state mismatch | Cancel and start again. Paste the newest full callback URL into the same pending login. The default CLI timeout is three minutes. |
| CLI help only mentions a loopback listener | Run `grid plan auth login --help` or `xk plan auth login --help`. Use a build that documents the shll.ai copy-and-paste flow and a matching server. |
| Verified login, empty Plans list | Check the selected host, user and workspace. Try `plan list --all` with the appropriate CLI. The default list shows bound projects and projects carrying the `plan` label. |

To remove one connection, select **Disconnect** beside its workspace and confirm. From the CLI use `grid plan auth clear --account acme` or `xk plan auth clear --account acme`, substituting your slug. Omitting `--account` clears all local accounts for that product. To revoke the app in Linear as well, follow [Linear’s app management instructions](https://linear.app/docs/third-party-application-approvals).
