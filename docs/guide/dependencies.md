# Prepare public Python dependencies

The experimental `scripts/dependencies/prepare.py` broker downloads an explicitly
reviewed set of public Python wheels without running package code on the host.
It does not resolve dependencies or change a session's network policy. Source
archives, private registries, credentials, redirects and arbitrary hosts are
unsupported. A hash proves correspondence with the reviewed lock, not that a
package is trustworthy. Review the entire transitive wheel set before approval.

Python 3 with TLS support is required on the host. The guest needs Python and
pip; Saint's current images do not promise pip. Provision a reviewed image before
using this workflow. Native guest installation has not been qualified.

Create a JSON lock with exactly `version: 1` and a `wheels` array. Each entry
contains `filename` (a wheel filename), `url` (its canonical HTTPS URL beneath
`https://files.pythonhosted.org/packages/`) and `sha256` (64 lowercase hexadecimal
characters from a trusted lock). URLs must end in that filename. Include every
transitive dependency and compatible platform wheel; no online resolver runs.

Run on the host, with a private destination outside all guest mounts:

```sh
python3 scripts/dependencies/prepare.py reviewed-wheels.json PRIVATE_PARENT --approve-public-downloads
```

The flag authorizes those exact public downloads. The broker ignores proxy
settings, supplies no authentication and verifies each hash before publishing a
fresh private artifact directory. It never extracts wheels or invokes pip.
Limits are 1 MiB of lock data, 64 wheels, 64 MiB per wheel, 256 MiB total and
120 seconds for transfers. Hash mismatches, timeouts, path substitutions and
unsupported destinations fail; partial artifacts are removed through retained
directory descriptors. The destination must be owned by the caller, not writable
by group/others, and have no symlink path components. Other processes running as
the same host user remain trusted; these checks do not isolate that user.

Copy only the returned directory's verified wheel files into a dedicated
`wheelhouse` directory in the explicitly selected disposable project. Never mount
the private broker parent or host caches. After copying, treat the guest copy as
untrusted and never execute it on the host. In the guest, install into a dedicated
virtual environment using the offline mode:

```sh
python3 -m pip --isolated --disable-pip-version-check install --no-index --no-cache-dir --only-binary=:all: --find-links wheelhouse -r reviewed-requirements.txt
```

The requirements file must pin the reviewed versions. Use pip's `--require-hashes`
with matching hashes when the shared wheelhouse can be modified. Do not put
remote/direct URL requirements in that file: offline `--no-index` disables index
resolution, not explicit URLs. No package scripts are run by the broker; installing
and importing wheels can execute package code inside the guest.

This path grants no additional guest egress. Offline resolution fails for missing
packages without an index lookup; a malicious package making its own network
requests is still governed by the session's proxy policy. Session-scoped deny-only
policy and pane integration remain separate integration work. This broker alone
is not proof of network isolation or zero-prompt native builds.

`make dependencies-check` exercises synthetic wheel download/hash validation,
path replacement, deadline expiry, an offline pip install and Python build, and
missing-package refusal. It uses no public downloads. Apple container, herdr,
real packages and live network behavior remain unverified.
