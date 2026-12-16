# Security policy

OpenOutbox holds API tokens, mail content and recipient addresses, so we treat security reports as a priority.

## Reporting a vulnerability

Report vulnerabilities privately through GitHub:
[open a private report](https://github.com/kodbrew/openoutbox/security/advisories/new) (the **Security** tab of the
repository, **Report a vulnerability**). This is the only channel. Do not open a public issue, pull request or
discussion for a security problem, and do not report by email.

A useful report includes:

- the version or commit you tested;
- the component: server (API, SMTP submission or relay, sender, feedback consumer), an SDK, the container image or a
  workflow;
- the steps to reproduce, with a request or a small script if you have one;
- what an attacker gains, and what access they need first (none, a test or live token, database or AWS access);
- any logs or output, with real addresses, mail content and secrets removed.

We aim to acknowledge a report within 7 days and keep you informed until the issue is fixed. When a fix is released
we publish a GitHub security advisory and credit you, unless you prefer to stay anonymous.

Please give us a reasonable time to release a fix before you disclose the issue publicly. While testing, do not send
mail to people who did not agree to it, and do not access, change or delete data that is not yours.

## Supported versions

Only the latest minor release receives security fixes. Upgrade to it before reporting, if you can.

## Bug bounty

There is no bug bounty program.
