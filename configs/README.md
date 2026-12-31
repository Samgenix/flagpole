# Example configs

One directory per tenant. `owners.yaml` lists who may change the tenant's configs; every other file is one config, named after its key. A config of type `flag` is a feature flag: a rollout percentage and optional rules, as in [`demo/new_checkout.yaml`](demo/new_checkout.yaml). A config of type `experiment` splits users between named variants by weight, as in [`demo/button_color.yaml`](demo/button_color.yaml).

```bash
go run ./cmd/flagpole validate configs
```

The owner names here are made up.
