# Astra

This fork's iPhone app is called Astra and can stand beside Alma on one phone.
Its assistant is Astra too. The Xcode project, targets and module keep the name
Alma so upstream changes merge, and so do the keys of the `.strings` files,
which are upstream's English words. After a merge run

```sh
node scripts/astra-words.mjs
```

It puts the name into the texts people read and lists any new one it has no
rule for. The computer still introduces its assistant as Alma, so a bot's name
that comes from there does too.

| | |
| --- | --- |
| Bundle id | `me.cyberkiller1999.astra` (`.widgets`, `.share`, `.tests`, `.uitests`) |
| Links | opens `astra-app://…`; also reads the `alma://connect` pairing codes and `alma://thread` references the computer writes |
| Keychain | service `me.cyberkiller1999.astra.pairing`, group `me.cyberkiller1999.astra.share` |

## Signing

A simulator build needs no team. For a phone, put your own in
`Config/Signing.local.xcconfig`, which git ignores:

```
DEVELOPMENT_TEAM = XXXXXXXXXX
```

Or build without a team and sign the result with a tool of your choice:
`scripts/ipa.sh` writes an unsigned IPA to `build/ipa`, and a second one
without the widgets and the share sheet for a profile that covers one bundle
id only. The share sheet's keychain group is worked out on the phone, from
whichever team signed the app.

## Notifications

Pushes go through Alma's relay, whose key belongs to yetone's team, so they
don't reach an app signed by anyone else. Debug builds leave the push
entitlement out: a free Apple ID can't sign it either.

## Logo and icons

The simple interface (`Alma/Simple`) carries the mark and the icons of
[Astra](https://github.com/1999cyberkiller), the owner of this fork.

- **Logo**: `AstraLogo.imageset` and `AstraStar.imageset` in
  `Alma/Resources/Assets.xcassets`. They are the owner's mark and are not
  covered by this repository's MIT licence. A fork of this fork should replace
  them.
- **App icon**: the same star, 800 of 1024 wide with its crossing in the
  middle, on white, `#1a1a1e` or orange. iOS 26 and later draw
  `Alma/Resources/AppIcon.icon`; earlier ones use the PNGs in the three
  `AppIcon*.appiconset`, and the app shows the `AppIcon*-Display` copies. The
  widgets' small mark is `AlmaMark` in `AlmaWidgets`.
- **Line icons**: not in this repository, because the set is private. Copy the
  ones in use into the app before a build:

  ```sh
  node scripts/sync-astra-icons.mjs <a checkout of the icon set>
  xcodegen generate
  ```

  They land in `Alma/Resources/AstraIcons.xcassets`, which git ignores. A build
  without them works and shows SF Symbols in their place.
  `Alma/Simple/AstraIcon.swift` lists the names; the script reads it.
