<!-- SPDX-License-Identifier: MIT -->

# Runner Schedules (`Pool` and `ScaleSet`)

Both `Pool` and `ScaleSet` (`garm-operator.mercedes-benz.com/v1beta1`) support an optional `spec.runnerSchedule` field to override `minIdleRunners`, `maxRunners`, and `enabled` during recurring weekly wall-clock time ranges.

The stored `spec.minIdleRunners`, `spec.maxRunners`, and `spec.enabled` fields remain the fallback baseline and are never mutated by the operator.

## Example

```yaml
apiVersion: garm-operator.mercedes-benz.com/v1beta1
kind: ScaleSet # or Pool
metadata:
  name: ubuntu-amd64
spec:
  # Baseline used outside all matching ranges
  minIdleRunners: 0
  maxRunners: 10
  enabled: true
  runnerSchedule:
    timeZone: America/New_York # IANA timezone; defaults to UTC
    ranges:
      # Warm pool and higher burst capacity during weekday business hours
      - days: [Monday, Tuesday, Wednesday, Thursday, Friday]
        start: "08:00"
        end: "18:00"
        minIdleRunners: 5
        maxRunners: 20
      # Disable runners over the weekend
      - days: [Saturday, Sunday]
        start: "00:00"
        end: "23:59"
        enabled: false
```

## Semantics

### Time Ranges & Timezones
- **`timeZone`**: Any valid IANA timezone (e.g., `UTC`, `Europe/Berlin`, `America/New_York`). Defaults to `UTC` when omitted. `"Local"` is rejected.
- **Start-inclusive, end-exclusive**: A range `08:00`–`18:00` is active from `08:00` through `17:59` local wall time and inactive at `18:00`.
- **Overnight ranges**: When `start > end` (e.g., `22:00`–`06:00`), `days` identifies the starting weekday; the range extends into the next calendar day until `end`.
- **Daylight Saving Time (DST)**: Ranges are evaluated in local wall time. During spring-forward gaps, transitions fire at the exact DST jump instant. During fall-back repeated hours, both occurrences of repeated wall-clock minutes are evaluated and transitioned accurately.

### Field Overrides & Overlap Resolution
Each range must specify at least one of `minIdleRunners`, `maxRunners`, or `enabled`. Unspecified fields fall back to the resource's baseline `spec` (or another overlapping range).

When multiple ranges match the current time, each field resolves independently using a **"most capacity / availability wins"** rule:
- **`minIdleRunners`**: Highest value among matching ranges that set `minIdleRunners`.
- **`maxRunners`**: Highest value among matching ranges that set `maxRunners`.
- **`enabled`**: `true` wins over `false` among matching ranges that set `enabled`.

If independent overlapping ranges would otherwise produce `effectiveMinIdleRunners > effectiveMaxRunners`, `effectiveMinIdleRunners` is clamped to `effectiveMaxRunners`.

### Status Observability
When `spec.runnerSchedule` is configured, both `Pool` and `ScaleSet` populate `status.schedule`:

```yaml
status:
  schedule:
    effectiveMinIdleRunners: 5
    effectiveMaxRunners: 20
    effectiveEnabled: true
    nextTransitionTime: "2026-01-05T23:00:00Z"
```

Use `kubectl get pools,scalesets -o wide` to view the `EffectiveMinIdle` column alongside baseline `MinIdleRunners` and `MaxRunners`. Removing `spec.runnerSchedule` clears `status.schedule`.

### Reconciliation & Resource-Specific Behavior
- **Dynamic transition requeuing**: Rather than polling on a fixed interval, both controllers compute the exact `nextTransitionTime` and set `RequeueAfter` to reconcile when the next boundary is crossed.
- **Validation**: CRD CEL rules, the `Pool` validating webhook, and in-reconciler validation reject malformed schedules (invalid timezone, `start == end`, empty overrides, or `minIdleRunners > maxRunners`). Invalid specs mark the resource `Ready=False` (`InvalidSpec`) without calling GARM.
- **`Pool` scale-down**: When `effectiveMinIdleRunners` decreases (including to `0`), `PoolReconciler` applies its standard idle-runner scale-down logic (immediately deleting idle runners at `0`, or trimming old idle runners above `effectiveMinIdleRunners`).
- **`ScaleSet` scale-down**: `ScaleSetReconciler` updates the remote scale set's `min_idle_runners`, `max_runners`, and `enabled` fields in GARM; GARM manages runner provisioning and scale-down asynchronously.
- **Paused / deleting resources**: Paused resources are not reconciled; deleting resources bypass schedule evaluation.
