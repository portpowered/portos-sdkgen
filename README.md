# portos-sdkgen

`portos-sdkgen` generates the Port OS client SDKs (Go, TypeScript, Python, Rust, Swift, Kotlin) from the published contract,
`@portpowered/reference-data`. It works in two steps:

1. **`ir`** reads the contract (`generated/openapi/openapi.json` and `generated/capabilities/capabilities.json`) and
   writes one normalized, language-neutral document, `portos.ir.json`. The IR types live in [`ir/ir.go`](ir/ir.go).
2. **`emit`** turns the IR into one SDK's `generated/` folder. Emitters read only the IR, never OpenAPI.

A third command, **`diff`**, compares two IR files and says whether the change is breaking, a feature or nothing, so
the SDK release tooling can pick the version bump.

## Commands

```sh
# Build the IR from a contract release.
go run ./cmd/portos-sdkgen ir \
  --openapi ../_contract/package/generated/openapi/openapi.json \
  --capabilities ../_contract/package/generated/capabilities/capabilities.json \
  --contract-version 0.5.27 \
  --out ../_contract/portos.ir.json

# Emit one SDK's generated code (the emitter owns --out completely).
go run ./cmd/portos-sdkgen emit --lang go|ts|python|rust|swift|kotlin --ir portos.ir.json --out <sdk repo>/generated

# Classify the change between two IR files.
go run ./cmd/portos-sdkgen diff --old old.ir.json --new new.ir.json
```

`ir` validates the document before writing it and fails loudly on a dangling reference, a duplicate name or an
unsupported construct. The output is byte-stable: the same contract always gives the same bytes.

`diff` always exits 0. Its first line is `breaking`, `feature` or `none`; every following line is one change,
prefixed with its level, breaking changes first:

```text
breaking
breaking: field Endpoint.state became required
feature: operation enumerateReminders added
```

- **breaking**: a removed operation, type, field, enum value, union variant or tag, capability, capability message,
  attribute or configuration; a field, parameter or request body that became required (or a new required one); a
  changed type, kind, HTTP method, path, group, payload or direction; a field that became nullable; a new scope.
- **feature**: anything added, or something that became optional.
- **none**: only descriptions, examples or the contract version changed.

If an emitter package does not compile while you work on another one, build without the emitters:
`go run -tags noemit ./cmd/portos-sdkgen ir ...` (the `ir` and `diff` commands still work).

## IR rules

The package comment of [`ir/ir.go`](ir/ir.go) is the contract emitters rely on. The builder (`internal/build`) adds:

- **References.** Every `$ref` is resolved: schemas, parameters, request bodies and responses in the OpenAPI file, and
  the schema-relative `#/properties/...` pointers inside capability schemas. Each `TypeRef.Ref` names a type in
  `types`.
- **allOf** members are flattened into one object's fields (required flags merged). A single-member `allOf` that only
  wraps a `$ref` with a description is that reference, with the description kept on the field.
- **oneOf/anyOf** become unions. `discriminator.mapping` values become type names; without a mapping (or when the
  mapping points outside the document, as in `spatial@1.0`), tag values are read from each variant's single-valued
  `enum`/`const` property. A `oneOf` that only adds `required` constraints to an object is ignored.
- **Nullable.** `nullable: true` sets `TypeRef.Nullable` (and `Field.Nullable` on fields).
- **Objects** with properties, or with `additionalProperties: false`, are named object types; a schema with only
  `additionalProperties` is a map; `{"type": "object"}` alone is a map of `any`. Fields are sorted by wire name.
- **Component schemas** keep their names (first letter upper-cased). A component that is not an object, enum or union
  (a named string, list or map) is an `alias` type. A key that is not an identifier, or that belongs to a bundler
  collision family (`configuration`, `configuration-2`, ...), gets a derived name: `<Interface>Configuration` from
  `x-name` for capability configurations (e.g. `ContactsProviderConfiguration`), else its `title`, else the
  PascalCase key (`item-2` -> `Item2`). Every type name matches `^[A-Z][A-Za-z0-9]*$`; the build fails otherwise.
- **`x-go-type`** on an inline schema that names a component (the 198 capability-envelope `header` objects say
  `MessageHeader`) is a reference to that component.
- **Names** of anonymous schemas come only from their location, in PascalCase:

  | Location | Name |
  | --- | --- |
  | property `f` of type `P` | `P` + `F` |
  | array items / map values of `H` | `H` + `Item` / `H` + `Value` |
  | union variant | union + tag value, else + `title`, else + `Option<n>` |
  | request body / first 2xx response / other response | `<OperationId>Request` / `<OperationId>Response` / `<OperationId><Status>Response` |
  | operation parameter / component parameter | `<OperationId><Param>` / `<ComponentName>` |
  | capability message payload | the OpenAPI component with the same `x-namespace`, `x-name`, `x-version` (e.g. `PowerInterfaceTurnOnMessage`), else `<Interface><Message>Message` |
  | capability attribute | `<Interface><Attribute>Attribute` |
  | capability configuration | the OpenAPI component with the same `x-namespace`, `x-version` and `x-type: configuration` (e.g. `CameraInterfaceConfiguration`), else `<Interface>Configuration` |

  A message payload or configuration reuses its OpenAPI component only when the structures match (refs inlined,
  docs, `x-*` and discriminator mapping targets ignored, `required` order ignored). On a mismatch `ir` prints a
  warning to stderr and builds the type from capabilities.json, so nothing is silently picked.

  Component names are reserved first; a later collision gets the smallest numeric suffix (none occur in 0.5.27).
- **Operations.** `group` is the lowerCamel first tag; `auth` is `none` when any security requirement is empty
  (`security: []` or `[{}]`), else `bearer`; `scopes` come from the `oauth2` requirements; `success` is the first 2xx
  JSON response; `idempotent` is true for GET, HEAD, PUT, DELETE and for operations taking an `Idempotency-Key`
  header. `pagination` is set when the operation takes a `nextToken` query parameter and its success object has a
  `nextToken` field (top-level, or inside one object field: `responseContainer`, e.g. `paginationContext`) plus
  exactly one items array other than `errors`; `pageSizeParam` is `maxResults` when present.
- **Excluded operations** are listed with their reason in [`internal/build/excluded.go`](internal/build/excluded.go):
  webhook receivers, Tuya onboarding, `getMetrics`, `pushToMessageGateway` and the browser-only OAuth UI steps. Token,
  device-authorization, dynamic client registration and well-known metadata operations stay. Component schemas
  reachable only from excluded operations are dropped.
- **Errors.** `errorCodes` and `errorFamilies` are the `ErrorCode` and `ErrorFamily` enums of the `Error` schema.
- **Contract.** `specHash` is `sha256:` + hex SHA-256 of the `openapi.json` bytes followed by the `capabilities.json`
  bytes.
- **Order.** Types sorted by name, operations by (group, operationId), capabilities by (name, version), messages and
  attributes by name, responses by status; parameters keep spec order; map keys are sorted.

## How SDK repos regenerate

Each SDK repo owns a generated folder that only `portos-sdkgen` writes, and a `contract.json` that records where it
came from:

```json
{
  "referenceData": "0.5.28",
  "sdkgen": "<portos-sdkgen commit or module version>"
}
```

Three commands read the contract straight from the npm registry (the tarball is checked against the registry's
sha512 integrity; nothing else in the package is unpacked):

```sh
# Resolve a version or dist-tag; with --out, also build that release's IR.
portos-sdkgen contract --version next [--out portos.ir.json]

# Emit an SDK from the release contract.json names (what each SDK's CI runs, then `git status` must be clean).
portos-sdkgen generate --config contract.json --lang go --out generated

# Move to the newest release a dist-tag names: if it is newer than contract.json's, build both IRs, diff them,
# emit, and rewrite contract.json. Prints key=value lines for $GITHUB_OUTPUT.
portos-sdkgen update --config contract.json --tag next --lang go --out generated --summary summary.md
```

`update` prints `changed=true|false`, `previous`, `version` and, when changed, `level` (`breaking`, `feature`,
`none`) and `prefix` (`feat!`, `feat`, `fix`): the conventional-commit type of the update commit.

SDK repos run the generator pinned by `contract.json`'s `sdkgen` field, so a generator change reaches an SDK only when
that pin moves:

```sh
go run github.com/portpowered/portos-sdkgen/cmd/portos-sdkgen@<sdkgen> generate --lang go --out generated
```

Each SDK has a daily `contract-update` workflow that runs `update`, then the SDK's own build and tests, and proposes
the result as a pull request (see the SDK repo's `RELEASING.md`).

## Tests

```sh
go test ./internal/...                                  # builder + diff
go test ./internal/build -run TestGolden -update        # rewrite testdata/fixture/portos.ir.golden.json
go test ./emit/<lang>/...                               # one emitter's golden tests
```

`internal/build` has a golden test on the fixture contract in `testdata/fixture/` (allOf flattening, discriminated
unions, inline enum naming, pagination, nullable, capability interfaces, exclusions), a test that spells out the rules
the golden file encodes, and a test that builds the real contract from `../_contract/package` when it is present.
