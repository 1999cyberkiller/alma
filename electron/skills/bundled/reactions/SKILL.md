---
name: reactions
description: React to a message with an emoji. Works in Alma's own chat, Telegram, Discord, and Feishu.
allowed-tools:
    - Bash
description-zh: "用表情回应消息，适用于 Alma、Telegram、Discord 和飞书"
description-ja: "メッセージに絵文字でリアクション。Alma、Telegram、Discord、Feishu で使える"
---

# Reactions Skill

React to a message with an emoji reaction. Platform is auto-detected from the current chat context.

## Alma's own chat

In a conversation in the Alma app (desktop, phone), react to the user's latest message:

```bash
alma react 🎉
alma react 👍 --message MESSAGE_ID   # a specific message
alma react 🎉 --remove               # take your reaction back
```

The reaction shows as yours; the user's own reactions are never replaced.

## Telegram

```bash
curl -s -X POST http://localhost:24001/api/reaction/set \
  -H 'Content-Type: application/json' \
  -d '{"emoji": "👌", "messageId": 12345}'
```

## Discord

```bash
curl -s -X POST http://localhost:24001/api/discord/reaction \
  -H 'Content-Type: application/json' \
  -d '{"channelId": "CHANNEL_ID", "messageId": "MSG_ID", "emoji": "👌"}'
```

## Feishu

Feishu uses emoji type strings (e.g. "THUMBSUP", "HEART", "LAUGH", "OK", "FIRE").

```bash
curl -s -X POST http://localhost:24001/api/feishu/messages/MSG_ID/reaction \
  -H 'Content-Type: application/json' \
  -d '{"emoji": "THUMBSUP"}'
```

Common Feishu emoji types: THUMBSUP, HEART, LAUGH, SURPRISED, CRY, OK, FIRE, CLAP, PRAY, MUSCLE, PARTY, FACEPALM, JIAYI (加一/+1)

## Emoji

Choose any emoji that fits the mood naturally. Common ones: 👍 ❤ 🎉 😂 😢 😮 🔥 🤔 👎 🙏 🥰 🤣 👌 🫡 💯 🤝

Note: Each platform has different supported emoji. If rejected, just means that emoji isn't supported on the platform.

## When to Use

- Message evokes genuine emotion — excitement, gratitude, humor, surprise
- Something funny or heartwarming
- A simple acknowledgment when words aren't needed
- **In group chats: react 👌 when you agree to someone's request** (use messageId from `[msg:xxx]`)

## When NOT to Use

- Don't react to every message
- Neutral or factual messages don't need reactions
