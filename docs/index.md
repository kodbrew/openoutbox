---
layout: home
description: A self-hosted mail sending service on Amazon SES. One queue, one owner of the SES limits, and bounce and complaint handling for all your applications.

hero:
  name: OpenOutbox
  text: Mail for all your apps, through one careful queue.
  tagline: Your applications hand their mail to OpenOutbox. It queues it, keeps every app inside the Amazon SES limits, retries safely, and turns bounces and complaints into statuses and suppressions, on your own servers.
  actions:
    - theme: brand
      text: How it works
      link: /how-it-works/
    - theme: alt
      text: Quick start
      link: /quick-start/
    - theme: alt
      text: GitHub
      link: https://github.com/kodbrew/openoutbox

features:
  - title: A durable queue with priorities
    details: Critical, transactional and bulk. Inside a class, applications take turns by weight, and old mail is never starved. Mail is sent at least once: a send that fails is retried, and in rare cases a message can go out twice.
  - title: One owner of the SES limits
    details: One rate limiter and one rolling 24-hour quota cover every application and every replica. When SES throttles, sending pauses, cools down and warms up again on its own.
  - title: Bounces and complaints handled
    details: SES events come back through SNS and SQS. Hard bounces and complaints are suppressed per sender domain, and three soft bounces in a row for a week.
  - title: A reputation gate per application
    details: An application whose bounce or complaint rate climbs is stopped before it puts the whole SES account at risk. The others keep sending.
  - title: API, SDKs and SMTP
    details: Send over gRPC, Connect or plain JSON, with the Go, TypeScript and Kotlin SDKs, or over SMTP. A relay mode passes a mail server's own mail to SES byte for byte.
  - title: One binary and PostgreSQL
    details: No broker and no cache. Run two or more replicas; they share the work and one leader sends. Content is purged after 7 days and addresses are hashed after 30.
---
