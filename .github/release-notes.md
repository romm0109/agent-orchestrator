This version has everything in [PullCrew 0.16.3-fork.7](https://github.com/romm0109/agent-orchestrator/releases/tag/v0.16.3-fork.7), plus the changes below. It also contains all the fixes that were prepared as 0.17.0.

## New

- **Connect to PullCrew on another computer without an account:** in **Settings > Remote hosts**, enter that computer's address and its pairing code. You don't need to sign in, and it works on a network without internet. Install this version on both computers.
- **Skip the certificate check:** each remote computer has this switch, for a company network with its own certificates. It is off by default. Turn it on only on a network you trust, because PullCrew then can't tell whether it reached the right computer.
- **More on a remote computer:** a project's services, plugins and reviewers now work there too. In **Settings > Plugins** and **Settings > Reviewers**, choose the computer in the menu. Docker mode, scripts and environment settings work only on the computer itself.
- **Minimize a question:** when an agent asks you something above the message box, press **–** to shrink it to one line and read the chat behind it. **Answer** opens it again, and the answers you already picked are kept.
- **PullCrew on OpenShift:** the source code has the files to run PullCrew in a pod without internet. This has not been tried on a real OpenShift. Setup is in [docs/openshift.md](https://github.com/romm0109/agent-orchestrator/blob/main/docs/openshift.md).

## Fixed

- **Long file names on Windows:** PullCrew now lets Git use paths longer than 260 characters, so a session no longer stops with "Filename too long". You don't need to change a Git setting.
- **Services:** several can start at the same time, also when they share a folder. **Start all** starts only the ones that aren't running, and stopping one leaves the others running.
- **Services on Windows:** **Stop** and **Stop all** now work instead of failing with "exit status 128". A check address such as `/live` is no longer changed to a Windows path like `C:/Program Files/Git/live`. Services already saved with a wrong address repair themselves.
- **Reviews that never started:** automatic reviews on your computer now also start when a worker changed your own folder, and when its folder has a file that Git can't add. If PullCrew can't read the changes, the Reviews tab shows the error. A review of your own folder also includes your other uncommitted edits there.
- **Reviews that never ended:** an OpenCode 2 reviewer that stops without an answer is tried again after about 1 minute, instead of showing "Reviewing" for up to an hour.
- **Questions to quiet workers:** when PullCrew asks a worker that stopped without reporting, the chat now shows the question, such as "PullCrew asked: are you done, stuck or waiting?" It used to be a closed line named "Automation update".
- **Review comments:** your text no longer disappears when a reviewer comments while you type.

## Install

If you are updating from 0.16.3-fork.6 or older, read [what changes in 0.16.3-fork.7](https://github.com/romm0109/agent-orchestrator/releases/tag/v0.16.3-fork.7) first. Reviews move to your own computer in that version.

1. Quit PullCrew or Orchestrator.
2. Make a copy of your data.

   On Mac or Linux, in Terminal:

   ```
   cp -Rp ~/.ao ~/.ao-backup-before-0.18.0
   ```

   On Windows, in PowerShell:

   ```
   Copy-Item -Recurse "$HOME\.ao" "$HOME\.ao-backup-before-0.18.0"
   ```

3. **Only if you still have the old Orchestrator app:** remove it, because PullCrew installs next to it on Mac and Windows and the two can't run at the same time. Leave the `.ao` folder where it is, because your projects are in it.
   - **Mac:** move `Agent Orchestrator` from Applications to the Trash.
   - **Windows:** uninstall Orchestrator in Settings > Apps.
   - **Linux:** the `.deb` and `.rpm` should replace the old version. For an AppImage, delete the old file.
4. Install this version. If you already have PullCrew, it replaces it. On a Mac, choose **Replace** when you drag it to Applications. For an AppImage, delete the old file.

| Computer | File |
| --- | --- |
| Mac with Apple silicon (M1 or later) | `PullCrew-0.18.0-mac-arm64.dmg` |
| Mac with Intel | `PullCrew-0.18.0-mac-x64.dmg` |
| Windows | `PullCrew-0.18.0-windows-x64.exe` |
| Linux | `.AppImage`, `.deb` or `.rpm` |

The apps are not signed by Apple or Microsoft, so the first open is blocked:

- **Mac:** open the app once and close the warning. Then go to System Settings > Privacy & Security and choose **Open Anyway**. If macOS still refuses, run `xattr -dr com.apple.quarantine "/Applications/PullCrew.app"`. macOS may ask for the app's permissions again.
- **Windows:** choose **More info**, then **Run anyway**.

The app does not update itself. A manual update check may show an error. Download new versions from this page.

## Good to know

- **Connecting to another computer** was tested on one Windows machine, over its network address. It has not been tried between two separate computers with the Windows firewall between them.
- **Reviews on your computer** were tested with OpenCode 2 and scripted model answers, not with a real model or a real GitHub pull request. They are in the desktop app only. Your own comments don't get a "Fixed" mark, and the new texts are in English in every language.
- **Services** were tested on a Windows machine with the `ao` command, but nobody has clicked through the Services tab on Windows with these fixes. **Ask the orchestrator to fix it** was tested only up to sending the message.
- The long file name fix was tested on a Windows machine with a test repository. The Windows fixes from 0.16.3-fork.2 to 0.16.3-fork.6 have not been confirmed on a real Windows computer yet.
- Docker mode is off by default and has not been tested on a Mac or with real agent logins. Read the [0.16.3-fork.1 notes](https://github.com/romm0109/agent-orchestrator/releases/tag/v0.16.3-fork.1) before you turn it on.

`SHA256SUMS.txt` lists the checksum of every file.
