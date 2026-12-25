---
description: Prepare an AWS account so OpenOutbox can send through Amazon SES and read bounce, complaint and delivery events.
---

# AWS setup

This guide prepares an AWS account so OpenOutbox can send mail and read bounce, complaint and delivery events. You do
it once per AWS account and region.

What you set up:

1. a verified sender domain in SES (by hand, or automatically through Cloudflare);
2. SES production access;
3. a configuration set that sends events to an SNS topic, and an SQS queue subscribed to that topic;
4. an IAM user (or role) with a small policy, and the OpenOutbox settings that point at all of the above.

Placeholders used below: `<REGION>` (for example `eu-central-1`), `<ACCOUNT_ID>` (12 digits), `<DOMAIN>` (your sender
domain, for example `example.com`), `<CONFIG_SET_NAME>`, `<TOPIC_NAME>` and `<QUEUE_NAME>`. Any names work; this guide
uses `openoutbox` for the configuration set and `openoutbox-events` for the topic and the queue.

Use one region for everything: SES, SNS and SQS. OpenOutbox calls SES and SQS in `OPENOUTBOX_SES_REGION` (default
`eu-central-1`).

## 1. Sender domain

OpenOutbox sends only from domains whose status is `ready` in its own database. A domain becomes `ready` in one of two
ways.

<DomainSetup />

### Option A: by hand

1. In the SES console, open **Identities** and create a **Domain** identity for `<DOMAIN>`. Keep **Easy DKIM** on
   (RSA 2048-bit).
2. Optional but recommended: set a **custom MAIL FROM domain**, for example `send.<DOMAIN>`, with "use default MAIL FROM
   domain" as the behaviour on MX failure. This aligns SPF with your domain for DMARC.
3. Publish the DNS records SES shows you: three DKIM `CNAME` records, and for the MAIL FROM domain one `MX` record
   (`feedback-smtp.<REGION>.amazonses.com`, priority 10) and one `TXT` record (`v=spf1 include:amazonses.com ~all`).
   Add a DMARC record at `_dmarc.<DOMAIN>` if you have none (`v=DMARC1; p=none;` is a safe start).
4. Wait until SES shows the identity as **Verified**.
5. Tell OpenOutbox the domain is ready:

   ```sh
   openoutbox admin domain-set -domain <DOMAIN> -status ready
   ```

With `OPENOUTBOX_SENDER=ses` the leader then checks the domain like any manual domain (see mixed mode below). It only
reads an identity you created, never changes it, and follows its settings: the `MX` and SPF records it looks for are
those of your MAIL FROM domain, whatever its name, and none when you set no custom MAIL FROM. While SES and public DNS
agree the domain stays `ready`; when they stop agreeing it becomes `broken`. The MAIL FROM records are not part of that:
see [MAIL FROM domain](#mail-from-domain).

With the AWS CLI, steps 1 and 2 are:

```sh
aws sesv2 create-email-identity --region <REGION> --email-identity <DOMAIN>
aws sesv2 put-email-identity-mail-from-attributes --region <REGION> --email-identity <DOMAIN> \
  --mail-from-domain send.<DOMAIN> --behavior-on-mx-failure USE_DEFAULT_VALUE
```

### Option B: automatically, with Cloudflare DNS

If your domains are on Cloudflare, OpenOutbox can do all of option A by itself. Set `OPENOUTBOX_CLOUDFLARE_TOKEN` (or
`OPENOUTBOX_CLOUDFLARE_TOKEN_FILE`) together with `OPENOUTBOX_SENDER=ses`. The leader then checks every registered
domain (every minute while it is being set up, every 6 hours once it is ready) and:

1. finds the Cloudflare zone that holds the domain;
2. creates the SES identity if it is missing (Easy DKIM, RSA 2048-bit) and sets the MAIL FROM domain to
   `send.<DOMAIN>`, or to the domain's [MAIL FROM setting](#mail-from-domain);
3. creates the missing DNS records: the three DKIM `CNAME` records, the MAIL FROM domain's `MX` and SPF `TXT` records, and
   `_dmarc.<DOMAIN>` (`v=DMARC1; p=none;`) only at the zone apex and only when no DMARC record exists;
4. marks the domain `ready` once SES reports it verified, with DKIM successful. The MAIL FROM domain's state is shown
   but never holds the domain back (see [MAIL FROM domain](#mail-from-domain)).

It never overwrites a DNS record with different content. A conflicting DKIM record marks the domain `broken` (detail
`dns_conflict:<name>`) for you to fix. At the MAIL FROM name it writes nothing while another `MX` or another SPF record
is there (see [A name already in use](#a-name-already-in-use)). A `ready` domain that stops passing the SES checks also becomes `broken`, and
sending from it stops.

Register a domain with `openoutbox admin domain-set -domain <DOMAIN> -status pending`, or let an application register
its own sender addresses through `DomainService.RegisterSender` (allowed zones are set with
`openoutbox admin zone-allow -app <app> -zone <DOMAIN>`).

#### Domains on another DNS provider (mixed mode)

Each domain has a DNS mode, decided at its first check: `auto` when a Cloudflare token can see the domain's zone,
`manual` otherwise (without a token every domain is manual). The checks run whenever `OPENOUTBOX_SENDER=ses`; there is
no other switch. A manual domain is set up like an automatic one, except for the DNS records:

1. when the domain has no SES identity yet, OpenOutbox creates it (Easy DKIM, RSA 2048-bit) and sets the MAIL FROM
   domain to `send.<DOMAIN>` (or the domain's [MAIL FROM setting](#mail-from-domain)). An identity that already exists
   is only read: no MAIL FROM, DKIM or other attribute is touched by the checks, and the records below follow its own
   settings (its MAIL FROM domain, or no `MX` and SPF records when it has no custom MAIL FROM). The one exception is an
   admin changing the domain's MAIL FROM setting;
2. you publish the records it lists (for an identity it created, the same records option B writes on Cloudflare);
3. the leader looks the records up in public DNS on its usual schedule and marks the domain `ready` once the DKIM
   records resolve and SES reports the identity verified, with DKIM successful. Until then the domain stays `pending`,
   with the first missing DKIM record in its detail (for example `dns_missing:<token>._domainkey.<DOMAIN>`). The MAIL
   FROM records are listed too, but they never hold the domain back.

The records, with their real values and what public DNS has for each (`ok`, `missing`, `differs`, or `in_use` when the
MAIL FROM name has another `MX` or SPF record):

```sh
openoutbox admin domain-dns -domain <DOMAIN>
```

| Name | Type | Value |
|---|---|---|
| `<token>._domainkey.<DOMAIN>` (three) | CNAME | `<token>.dkim.amazonses.com`; required for `ready` |
| `send.<DOMAIN>` (or the existing identity's MAIL FROM domain) | MX | `10 feedback-smtp.<REGION>.amazonses.com`; for the custom MAIL FROM |
| `send.<DOMAIN>` (or the existing identity's MAIL FROM domain) | TXT | `v=spf1 include:amazonses.com ~all`; for the custom MAIL FROM. One SPF record that already includes `amazonses.com` will do |
| `_dmarc.<DOMAIN>` | TXT | `v=DMARC1; p=none;`, listed only when neither the domain nor a parent domain has a DMARC record; recommended, not required |

The DKIM tokens come from SES, so the CNAME records appear after the domain's first check. The admin API has the same
list (`GET /admin/api/domains/<DOMAIN>/dns`) and a "check now" (`POST /admin/api/domains/<DOMAIN>/dns/check`).

The admin UI shows the same list on the domain's page, with a copy button for each value. There is no switch to use the
Cloudflare token only for the SMTP certificate (`OPENOUTBOX_SMTP_ACME=1`): with `OPENOUTBOX_SENDER=ses`, setting it
turns the Cloudflare automation on.

The Cloudflare API token needs **Zone: Read** and **DNS: Edit**, limited to the zones you send from. OpenOutbox writes
only these records, and refuses any other name or type before calling Cloudflare:

| Name | Type | Why |
|---|---|---|
| `<selector>._domainkey.<DOMAIN>` | CNAME | SES Easy DKIM |
| `<label>.<DOMAIN>` | MX, TXT | custom MAIL FROM and SPF: `send` unless the domain's MAIL FROM setting names another label. The MX may only point to `feedback-smtp.<REGION>.amazonses.com` and the TXT may only be an SPF record that includes `amazonses.com` |
| `_dmarc.<DOMAIN>` | TXT | only when none exists |
| `_acme-challenge.<host>` | TXT | the SMTP certificate (`OPENOUTBOX_SMTP_ACME=1`), removed after validation |

### MAIL FROM domain

The MAIL FROM domain is the domain of the bounce address (Return-Path) of every message. Receivers check SPF on it, and
SES takes bounces and complaints there. Each sender domain has a MAIL FROM setting:

- **a label** (default `send`): the MAIL FROM domain is `<label>.<DOMAIN>`, for example `bounce.example.com`. The label is
  one DNS label: lowercase letters, digits and inner hyphens, up to 63 characters. The MAIL FROM domain is always a
  subdomain, never `<DOMAIN>` itself. Do not pick a name you use for anything else: SES needs its `MX` record, and the
  name should not receive or send mail of its own.
- **off**: no custom MAIL FROM. SES uses its own `amazonses.com` domain, SPF passes for that domain rather than yours, and
  DMARC relies on DKIM alone. No `MX` or SPF record is needed.

Change it on the domain's page in the admin UI (an admin), or with the admin API: `PUT
/admin/api/domains/<DOMAIN>/mail-from` with `{"enabled": true, "label": "bounce"}` for `bounce.<DOMAIN>`, or
`{"enabled": false}` for no custom MAIL FROM. A label that is not valid is refused (`invalid_mail_from_label`).

A change goes to the SES identity at once (`PutEmailIdentityMailFromAttributes`, "use default MAIL FROM domain" on MX
failure), in every DNS mode, also for a manual domain whose identity existed before: this is the only time OpenOutbox
changes such an identity. It is in the audit log (`domain.mail_from`); when SES refuses it, nothing changes and the
audit log has `domain.mail_from_failed`. It needs the domain checks (`OPENOUTBOX_SENDER=ses`). Then the domain is
checked at once:

- auto (Cloudflare): the new `MX` and SPF records are written;
- manual: the record list asks for the new records. Publish them before you change the setting.

Records of the previous MAIL FROM domain are never removed. If the domain has no SES identity yet, the identity is
created with the setting at the next check.

#### While SES checks it

SES checks a new MAIL FROM domain (a changed one, or the first one of a new domain) for its `MX` record. Until it
succeeds, and also when it fails, SES sends with its own MAIL FROM domain (`amazonses.com`): that is what "use default
MAIL FROM domain" on MX failure means. So the MAIL FROM state never holds a domain back. A `ready` domain stays `ready`
and keeps sending; only the bounce domain of its messages is SES's for a while. The domain's page shows the state as a
badge:

| State | Meaning |
|---|---|
| `pending` | SES is checking the `MX` record. Mail uses SES's default bounce domain meanwhile. |
| `retrying` | SES had a temporary failure and checks again. |
| `verified` | SES uses the custom MAIL FROM domain. |
| `failed` | SES stopped checking (it gives up after 72 hours). Mail keeps using SES's default bounce domain. |

After `failed`, fix the record (one `MX` record, SES's, and one SPF record), then use **Retry MAIL FROM setup** on the
domain's page, or `POST /admin/api/domains/<DOMAIN>/mail-from/retry`. It sets the identity's MAIL FROM domain once more,
so SES checks it again for 72 hours. It is in the audit log (`domain.mail_from_retry`, or
`domain.mail_from_retry_failed` when SES refuses it). It is refused unless the state is `failed`
(`mail_from_not_failed`).

#### A name already in use

A MAIL FROM domain needs exactly one `MX` record, SES's, and must not receive mail; a second `MX` record makes SES's
check fail, and SES's `MX` next to your own would break your inbound mail. It also may have only one SPF record: two are
a permanent SPF error. So when the name already has another `MX` record, or an SPF record that does not include
`amazonses.com` (or several SPF records):

- an admin's change to that name is refused before SES is touched, with `mail_from_name_in_use` and the records found
  (from the Cloudflare zone of an automatic domain, from public DNS otherwise);
- on Cloudflare, OpenOutbox writes no record at that name;
- the domain's page names the records found, in both modes, and the record list marks them `in_use`.

The domain is not held back by this either: SES sends with its own MAIL FROM domain until the name is fixed. Pick
another label, or remove those records. One SPF record that already includes `amazonses.com` is used as it is.

When you upgrade, every domain keeps `send`, except a manual domain whose existing identity already uses another
single label (its setting becomes that label) or no custom MAIL FROM (its setting becomes off), so the setting says what
SES has.

## 2. Production access

A new SES account is in the **sandbox**: it can send only to verified addresses, and only 200 messages a day. In the
SES console, open **Account dashboard** and choose **Request production access**. Describe what you send, how
recipients sign up, and how you handle bounces and complaints (OpenOutbox suppresses hard bounces and complaints, and
stops an application whose bounce or complaint rate gets too high).

In the sandbox you can still test with the SES mailbox simulator (for example `success@simulator.amazonses.com` and
`bounce@simulator.amazonses.com`). OpenOutbox's test tokens really send only to the simulator and to the addresses in
`OPENOUTBOX_TEST_ALLOW`.

There is nothing to set for the account's limits. OpenOutbox reads the sending rate and the 24-hour quota from SES
every 15 minutes and uses them as they are, so a raised limit applies by itself. This needs the `ses:GetAccount`
permission from step 4: without it, sending stays at 1 per second, unless you set `OPENOUTBOX_MAX_RATE`.
See [SES limits](/concepts/ses-limits/).

## 3. Feedback events: configuration set, SNS and SQS

OpenOutbox learns about bounces, complaints, deliveries and rejects from SES events. SES publishes them to an SNS
topic, SNS delivers them to an SQS queue, and the leader long-polls that queue:

<FeedbackPath />

There is no inbound webhook, so OpenOutbox needs no public endpoint for this. Without these settings, mail still
sends, but bounced addresses are not suppressed, message statuses stop at `sent`, and application reputation is not
tracked.

1. **SNS topic.** Create a standard topic `<TOPIC_NAME>`:

   ```sh
   aws sns create-topic --region <REGION> --name <TOPIC_NAME>
   ```

2. **SQS queue.** Create a standard queue `<QUEUE_NAME>` with the default settings (OpenOutbox sets a 60-second
   visibility timeout on each receive and deletes a message only after it has stored the event). A dead-letter queue is
   optional.

   ```sh
   aws sqs create-queue --region <REGION> --queue-name <QUEUE_NAME>
   ```

3. **Queue access policy.** Allow the topic to deliver to the queue. In the SQS console, edit the queue's access policy
   and add:

   ```json
   {
     "Effect": "Allow",
     "Principal": { "Service": "sns.amazonaws.com" },
     "Action": "sqs:SendMessage",
     "Resource": "arn:aws:sqs:<REGION>:<ACCOUNT_ID>:<QUEUE_NAME>",
     "Condition": { "ArnEquals": { "aws:SourceArn": "arn:aws:sns:<REGION>:<ACCOUNT_ID>:<TOPIC_NAME>" } }
   }
   ```

4. **Subscription.** Subscribe the queue to the topic. Leave **raw message delivery off**: OpenOutbox can read both
   forms, but with the SNS envelope every event has a unique id (the SNS message id), which OpenOutbox uses to ignore
   repeated deliveries.

   ```sh
   aws sns subscribe --region <REGION> --protocol sqs \
     --topic-arn arn:aws:sns:<REGION>:<ACCOUNT_ID>:<TOPIC_NAME> \
     --notification-endpoint arn:aws:sqs:<REGION>:<ACCOUNT_ID>:<QUEUE_NAME>
   ```

5. **Configuration set and event destination.** Create the configuration set and send its events to the topic. Select
   at least Bounce, Complaint, Delivery and Reject; Send and Delivery delay are recorded too.

   ```sh
   aws sesv2 create-configuration-set --region <REGION> --configuration-set-name <CONFIG_SET_NAME>
   aws sesv2 create-configuration-set-event-destination --region <REGION> \
     --configuration-set-name <CONFIG_SET_NAME> --event-destination-name sns-events \
     --event-destination '{"Enabled":true,"MatchingEventTypes":["SEND","REJECT","BOUNCE","COMPLAINT","DELIVERY","DELIVERY_DELAY"],"SnsDestination":{"TopicArn":"arn:aws:sns:<REGION>:<ACCOUNT_ID>:<TOPIC_NAME>"}}'
   ```

   **Topic access policy.** If the topic has a restrictive access policy, or is encrypted with a customer managed KMS
   key, SES needs explicit permission to publish to it. Allow it only for your account and this configuration set (in
   the SNS console, edit the topic's access policy and add):

   ```json
   {
     "Effect": "Allow",
     "Principal": { "Service": "ses.amazonaws.com" },
     "Action": "sns:Publish",
     "Resource": "arn:aws:sns:<REGION>:<ACCOUNT_ID>:<TOPIC_NAME>",
     "Condition": {
       "StringEquals": {
         "AWS:SourceAccount": "<ACCOUNT_ID>",
         "AWS:SourceArn": "arn:aws:ses:<REGION>:<ACCOUNT_ID>:configuration-set/<CONFIG_SET_NAME>"
       }
     }
   }
   ```

   With a customer managed KMS key, the key policy must also allow SES and SNS to use it.

6. **OpenOutbox settings:**

   ```sh
   OPENOUTBOX_SES_CONFIG_SET=<CONFIG_SET_NAME>
   OPENOUTBOX_SQS_QUEUE_URL=https://sqs.<REGION>.amazonaws.com/<ACCOUNT_ID>/<QUEUE_NAME>
   ```

   OpenOutbox sends every message with this configuration set and tags it (`kbmail_app`, `kbmail_message`, and for
   SMTP mail `kbmail_via`), so each event finds its message and application. The tag names keep the prefix of earlier
   releases for compatibility.

Bounces of relayed SMTP mail: if you use the SMTP relay and a domain does not use SES email feedback forwarding, list
it in `OPENOUTBOX_DSN_DOMAINS`; OpenOutbox then sends the original sender a bounce report itself. This also needs the
event queue.

## 4. IAM permissions

Create an IAM user (or a role, if OpenOutbox runs on AWS) with only this policy. It is also in
[`aws-ses-policy.json`](https://github.com/kodbrew/openoutbox/blob/master/docs/guides/aws-ses-policy.json). Replace the placeholders, and list each sender domain in the first
statement.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "SendFromOwnIdentities",
      "Effect": "Allow",
      "Action": ["ses:SendEmail", "ses:SendRawEmail"],
      "Resource": [
        "arn:aws:ses:<REGION>:<ACCOUNT_ID>:identity/<DOMAIN>",
        "arn:aws:ses:<REGION>:<ACCOUNT_ID>:configuration-set/<CONFIG_SET_NAME>"
      ]
    },
    {
      "Sid": "ReadAccountQuota",
      "Effect": "Allow",
      "Action": ["ses:GetAccount"],
      "Resource": "*"
    },
    {
      "Sid": "ReadFeedbackQueue",
      "Effect": "Allow",
      "Action": ["sqs:ReceiveMessage", "sqs:DeleteMessage"],
      "Resource": "arn:aws:sqs:<REGION>:<ACCOUNT_ID>:<QUEUE_NAME>"
    },
    {
      "Sid": "OptionalDomainAutomation",
      "Effect": "Allow",
      "Action": ["ses:GetEmailIdentity", "ses:CreateEmailIdentity", "ses:PutEmailIdentityMailFromAttributes"],
      "Resource": "arn:aws:ses:<REGION>:<ACCOUNT_ID>:identity/*"
    }
  ]
}
```

What each statement is for:

| Statement | Calls | When it is needed |
|---|---|---|
| `SendFromOwnIdentities` | SES v2 `SendEmail` (raw MIME) | always, with `OPENOUTBOX_SENDER=ses` |
| `ReadAccountQuota` | SES v2 `GetAccount` (sending rate and 24-hour quota) | always, with `OPENOUTBOX_SENDER=ses`; this action does not take a resource |
| `ReadFeedbackQueue` | SQS `ReceiveMessage`, `DeleteMessage` | with `OPENOUTBOX_SQS_QUEUE_URL` |
| `OptionalDomainAutomation` | SES v2 `GetEmailIdentity`, `CreateEmailIdentity`, `PutEmailIdentityMailFromAttributes` | the domain checks, with `OPENOUTBOX_SENDER=ses`. `GetEmailIdentity` is always used; the other two only when OpenOutbox creates an identity (option B, or a manual domain without one). Without them, domains whose identities you create yourself still work |

Notes:

- OpenOutbox sends with the SES v2 `SendEmail` call and raw content. `ses:SendRawEmail` is listed next to
  `ses:SendEmail` so raw sends are allowed whichever of the two IAM evaluates; remove it only after testing.
- When OpenOutbox creates identities, new domains are not known in advance. Either use `identity/*` in the first statement
  too, or add each domain before you register it. With `identity/*`, OpenOutbox may send from every identity in the
  account and region. To keep that small, run OpenOutbox in a dedicated AWS account (or one used only for SES).
- OpenOutbox makes no SNS calls. The configuration set publishes to SNS, and SNS writes to SQS, under their own
  permissions (step 3).
- You can add an `aws:SourceIp` condition to each statement if OpenOutbox leaves through a fixed address.

## 5. Credentials and settings

OpenOutbox uses the standard AWS credential chain: environment variables, a shared credentials file, or an instance or
task role. With Docker, put an access key in a credentials file mounted as a secret:

```ini
[default]
aws_access_key_id = <ACCESS_KEY_ID>
aws_secret_access_key = <SECRET_ACCESS_KEY>
```

```sh
OPENOUTBOX_SENDER=ses
OPENOUTBOX_SES_REGION=<REGION>
AWS_SHARED_CREDENTIALS_FILE=/run/openoutbox/aws_credentials
AWS_EC2_METADATA_DISABLED=true            # when not running on AWS
OPENOUTBOX_SES_CONFIG_SET=<CONFIG_SET_NAME>
OPENOUTBOX_SQS_QUEUE_URL=https://sqs.<REGION>.amazonaws.com/<ACCOUNT_ID>/<QUEUE_NAME>
# OPENOUTBOX_MAX_RATE=12                  # optional: stay below the account's own rate, which is read from SES
```

`compose.yaml` in the repository shows the same settings. If outbound traffic goes through a proxy, set `HTTPS_PROXY`;
OpenOutbox needs to reach `email.<REGION>.amazonaws.com` and `sqs.<REGION>.amazonaws.com`, plus `api.cloudflare.com`
(and the ACME directory) when the Cloudflare features are on.

## Check the setup

1. Start OpenOutbox. With the event queue set, the log has a `feedback.start` line; with the Cloudflare token, a
   `domain.start` line.
2. Send a message with a test token to `success@simulator.amazonses.com`, then to `bounce@simulator.amazonses.com`.
3. Within a minute the log shows `feedback.delivery` and `feedback.bounce` lines, and `GetMessage` reports the
   statuses `delivered` and `bounced`.
