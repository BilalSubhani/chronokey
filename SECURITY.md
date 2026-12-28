# Security policy

Chronokey stores every value your database has held, so security reports
are taken seriously.

## Reporting a problem

Please don't open a public issue. Report it privately instead: on GitHub,
open this repository's **Security** tab and choose
**Report a vulnerability**.

Include the version, how Chronokey was set up, the steps to reproduce it,
and what an attacker could do. Use made-up data, not real values or
passwords.

This is a one-person project with no paid bounty. I'll reply as soon as I
can, and credit you in the fix unless you'd rather not be named.

## Supported versions

Only the latest release gets security fixes.

## The public demo

`demo.chronokey.dev` holds fake data and is readable without a login on
purpose, so that isn't a vulnerability. Please don't run load tests or
automated scanners against it; test on your own copy.

## Running it safely

See the [security guide](https://chronokey.dev/guides/security/) for the
defaults and how to expose Chronokey safely.
