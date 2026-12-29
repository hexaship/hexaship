# Security

## Report a problem

Do not open a public issue for a security problem.

**Contact:** email security@hexaship.dev, or use **Report a vulnerability** on this repository's [Security tab](https://github.com/hexaship/hexaship/security/advisories/new). Both reach only the maintainer.

Say which commit you used (`hexaship version`), what you did, what happened and what an attacker gains. A small repro helps. Remove tokens, keys and private code first ([how to check](docs/support.md#check-before-you-post)).

## Supported versions

Hexaship is at 0.x. Only the latest commit on main gets fixes. Update by running the install line again.

## Scope

In scope:

- Getting out of a box, or reading host files, logins or keys from inside one. That includes reading the Claude token or the Codex login from inside a box.
- Publishing or uploading to a package registry from a box, or sending anything but GET or HEAD through the package proxy.
- Reaching a network address that is not on the allow-list, or getting anything but a model call through the relay.
- A merge or push without the person's yes for that exact commit.
- A change passing the gate although something was not tested.
- Secrets showing in logs, pull requests or anything pushed to GitHub.
- The dashboard accepting a change from another site or another computer.

The limits already listed in [docs/threat-model.md](docs/threat-model.md#known-gaps) are known. Reports that make one worse, or show a way round a control, are welcome.

Out of scope: problems in GitHub, Anthropic, OpenAI, podman or your package registries themselves, and attacks that need your own user account on your computer already.

## What to expect

This is a small project run by one person. We aim to answer, say whether we can reproduce it, and tell you when it is fixed. There is no promised response time and no bounty. Please give us time to fix it before you publish.
