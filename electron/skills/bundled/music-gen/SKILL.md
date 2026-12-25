---
name: music-gen
description: "Generate original songs with lyrics and vocals. Use when users ask to sing, create a song, make music, compose, or generate audio. Supports style prompts, custom lyrics, duration control, and instrumental mode."
allowed-tools:
  - Bash
description-zh: "生成带歌词和人声的原创歌曲，可以指定风格、歌词、时长或纯音乐"
description-ja: "歌詞とボーカル付きのオリジナル曲を生成。スタイル、歌詞、長さ、インストを指定できる"
---

# Music Generation Skill

Generate original songs with vocals, instruments and lyrics, on the user's own ACE-Step 1.5 API server or with Udio through PiAPI.

## When to Use

- User says "sing me a song", "make a song", "create music"
- User provides lyrics and asks for a song
- User describes a music style they want to hear
- User says "generate a song about..."

## Command

```bash
alma sing generate "style description" [--lyrics "lyrics text"] [--duration 60] [--instrumental]
```

### Parameters

| Flag | Default | Description |
|------|---------|-------------|
| `"style description"` | required | Music style/genre prompt (e.g. "dreamy lo-fi chill hop, female vocal") |
| `--lyrics "..."` | empty | Song lyrics with structure tags like `[verse]`, `[chorus]`, `[bridge]` |
| `--duration N` | 60 | Duration in seconds (10-600) |
| `--instrumental` | false | Generate without vocals |

### Output

Prints the saved MP3 file path to stdout. Send it with:
```bash
astra-app send file <chatId> <path>
```

## Examples

### Simple song
```bash
alma sing generate "upbeat pop rock, male vocal, energetic drums"
```

### Song with custom lyrics
```bash
alma sing generate "dreamy lo-fi chill hop, female vocal, warm piano" --lyrics "[verse]\nMidnight glow on my screen\nCoffee steam like a dream\n\n[chorus]\nLet the music carry me\nThrough the night so peacefully"
```

### Instrumental track
```bash
alma sing generate "epic orchestral cinematic, strings and brass" --duration 120 --instrumental
```

### Short jingle
```bash
alma sing generate "cute happy ukulele jingle" --duration 15
```

## Style Prompt Tips

- Include **genre** (pop, rock, jazz, lo-fi, classical, EDM, hip hop...)
- Include **vocal type** (female vocal, male vocal, choir...)
- Include **instruments** (piano, guitar, drums, synth, strings, brass...)
- Include **mood** (dreamy, energetic, melancholic, upbeat, dark, romantic...)
- Example: `"melancholic acoustic folk, female vocal, fingerpicked guitar, autumn evening vibe"`

## Lyrics Format

Use structure tags for song sections:
```
[verse]
First verse lyrics here
Line two of verse

[chorus]
Chorus lyrics here
Repeated refrain

[bridge]
Bridge section
Something different

[outro]
Ending lyrics
```

## Supported Languages

50+ languages for lyrics including English, Chinese, Japanese, Korean, Spanish, French, etc.

## Setup

`alma sing generate` uses the first backend that is configured:

1. **ACE-Step 1.5 API server** the user runs (local or on their own GPU machine):
   `alma sing config --acestep http://127.0.0.1:8001 [--start "<shell command that starts it>"]`
   (or `ACESTEP_URL` / `ACESTEP_START_CMD`). `--duration` applies here.
2. **Udio via PiAPI**: `alma sing config <piapi-api-key>` (key from app.piapi.ai, or `PIAPI_API_KEY`).
   Udio picks the length itself.

With neither, the command prints these two options and exits 1: tell the user, don't guess a server.

## Technical Notes

- Audio format: MP3, saved to `~/.config/astra-app/music/`
- ACE-Step: ~35-40s for 60s of audio; when the server isn't answering and a start command is set, it runs it and waits up to 120s for the models to load
- PiAPI: polls the task for up to 10 minutes
