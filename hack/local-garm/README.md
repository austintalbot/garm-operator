<!-- SPDX-License-Identifier: MIT -->

# Local `garm-server` + `garm-operator` on kind

Builds your local `garm` working tree (including uncommitted changes) and deploys it into the `kind-garm-operator` cluster so `garm-operator` (running via Tilt) can reconcile directly against it.

## Prerequisites

1. Start the kind cluster, local registry (`localhost:5000`), and `garm-operator` from the `garm-operator` repo root:
   ```bash
   task tilt-up
   ```

## Deploy `garm-server`

### Mode 1: Dummy provider only (fast build, no real runner pods)
Best for testing API/CRD reconciliation (e.g., `Pool`, `ScaleSet`, `runnerSchedule`):

```bash
task garm-deploy
# or: ./hack/local-garm/deploy.sh
```

This registers a stateful `dummy` provider (`providerName: dummy` in your `Pool` / `ScaleSet` CRs).

### Mode 2: Dummy + `garm-provider-k8s` (real k8s runner pods)
Builds `mercedes-benz/garm-provider-k8s` into the image and enables both `dummy` and `k8s` providers (runner pods launch in namespace `garm-runners`):

```bash
task garm-deploy-k8s
# or: ./hack/local-garm/deploy.sh --with-k8s-provider
```

Use `providerName: k8s` and `flavor: default` in your `Pool` / `ScaleSet` CRs.

### Rebuilding the SvelteKit WebUI

By default, `deploy.sh` skips rebuilding `../garm/webapp` so Go-only rebuilds stay fast. Pass `--build-webapp` whenever you change WebUI code:

```bash
task garm-deploy -- --build-webapp
# or: ./hack/local-garm/deploy.sh --build-webapp
```

### Mock Microsoft Entra ID (OIDC)

`garm-server` runs with a lightweight `mock-oidc` sidecar on port `5556` (`issuer_url = "http://localhost:5556"`) and `[entra_auth]` enabled (`allowed_groups = ["garm-users"]`, `admin_groups = ["garm-admins"]`).

1. Open `http://localhost:9997/ui/login` and click **Sign in with Microsoft Entra ID**.
2. Choose a persona on the mock Entra login page (or enter custom email/groups):
   - **Entra Admin** (`entra-admin@local.dev`, groups: `garm-admins, garm-users`) — full admin access.
   - **Entra Non-Admin User** (`entra-user@local.dev`, groups: `garm-users`) — logs in, non-admin.
   - **Unauthorized Outsider** (`outsider@local.dev`, no groups) — rejected with `403`.

## Iterating on `garm` changes

After editing files in `/Users/austintalbot/src/garm`, re-run `./hack/local-garm/deploy.sh` (with `--with-k8s-provider` if using k8s runners). It rebuilds `localhost:5000/garm:local`, pushes to the kind registry, and restarts `deploy/garm-server`.

Note: `garm-server` uses an `emptyDir` SQLite DB, so restarting the pod gives a clean database and `garm-operator` will automatically re-initialize (`first-run`) and re-reconcile CRs.

## Inspecting with `garm-cli`

Port-forward `garm-server`:

```bash
kubectl --context kind-garm-operator -n garm-server port-forward svc/garm-server 9997:9997 5556:5556
```

Then log in using the credentials from `config/overlays/local/manager_patch.yaml` (or run `garm-cli` directly inside the pod):

```bash
kubectl --context kind-garm-operator -n garm-server exec -it deploy/garm-server -- /bin/garm-cli --help
```

## Cleanup

Reset test CRs and `garm-server` (keeping the `kind` cluster running):

```bash
task clean-local-garm
# or: ./hack/local-garm/cleanup.sh
```

Gracefully clean up CRs, delete the `garm-operator` kind cluster, and remove `kind-registry`:

```bash
task delete-kind-cluster
# or: ./hack/local-garm/cleanup.sh --all
```

Add `--prune-images` to also delete local `localhost:5000/garm:local` and `localhost:5000/controller` images, or `--force` to skip waiting on graceful CR deletion and immediately strip finalizers.
