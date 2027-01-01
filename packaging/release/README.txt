Halyard {{VERSION}} for Windows (64-bit)
MCP server for WhatsApp: your AI app reads the chats you choose and writes
drafts; a message goes out when you press Send, or at the time you pick with
Send later.
Unofficial: not affiliated with or endorsed by WhatsApp or Meta.

This is an early version. WhatsApp may restrict accounts that use unofficial
programs, also if you only read. Provided "as is", without warranty (see
LICENSE).


WHAT IS IN THIS FOLDER

  bin\halyard.exe          the window: link your phone, choose chats, approve drafts
  bin\halyard-daemon.exe   the background program: WhatsApp link and encrypted archive
  bin\halyard-mcp.exe      started by your AI app; it makes drafts. In Claude
                           Code it sends only after an Allow in Claude's
                           question, or without asking if you switched that on
  LICENSE                  GPL-3.0
  THIRD_PARTY_NOTICES.md   licences of the code Halyard includes
  data\                    your encrypted archive, created at the first start

You need Windows 10 or 11 (64-bit), a phone with an active WhatsApp account, and a
computer that stays on while you want to receive messages. WhatsApp Desktop is not
needed and its files are never read. No administrator rights are needed.

EASIER: Halyard-Setup-{{VERSION}}.exe, published next to this zip, installs Halyard
into the same place with a double-click, and updates and removes it the same way.
This zip is for people who want to place the files themselves.


1. CHECK THE DOWNLOAD

Compare the zip's SHA-256 checksum with the line for it in SHA256SUMS.txt, which
is published next to the zip. In PowerShell, in the folder with the zip:

  Get-FileHash .\halyard-{{VERSION}}-windows-x64.zip -Algorithm SHA256

or in Command Prompt:

  certutil -hashfile halyard-{{VERSION}}-windows-x64.zip SHA256

Both values must be the same (upper or lower case does not matter). If they
differ, delete the zip and do not run anything from it.


2. UNPACK

Unpack the whole zip into a folder of your own, for example
%LOCALAPPDATA%\Programs. Keep the Halyard folder where it is afterwards: your
archive is kept in its data folder.

The archive opens only on this PC, for this Windows account, for now: its key
is kept in this PC's Windows Credential Manager. A copy of the data folder
cannot be opened on another PC yet.


3. WINDOWS WILL WARN YOU

The programs are not signed yet, so Windows warns before it starts them:
"Windows protected your PC". Click "More info", then "Run anyway". If Smart App
Control is on, Windows may block unsigned programs with no way past; then wait
for a signed release. Checking the checksum (step 1) is how you know the files
are the ones that were published.


4. START

Open bin\halyard.exe. It starts the background program and guides you through
linking your phone, choosing chats and connecting an AI app. Only you can scan
the code. You approve chats and messages: in the window, on the card, or with
an Allow in Claude Code's question (Halyard cannot see who answers it). The
last step starts Halyard each time you sign in (switched on by default; you can
switch it off there or later in Settings). While it is off, nothing is saved
after a restart until you open the window.

The same setup steps also run from a terminal, without the window:

  bin\halyard.exe doctor                        what works and what to do about the rest
  bin\halyard.exe setup --register-detected     add Halyard to the AI apps found here
  bin\halyard.exe setup --autostart on          start the background program at login

Add --json for output an AI app can read. Restart the AI app after setup.


5. UPDATE

Once a day Halyard asks GitHub for the newest version (it sends nothing about
you; GitHub sees your IP address, as with any visit; Settings switches it off).
When one is out, the window says so on Home and in Settings.

If you installed with Halyard-Setup, open the newer Halyard-Setup file: it
closes Halyard, replaces the programs and starts Halyard again. Your archive,
your linked phone and your settings stay as they are.

If Halyard is in %LOCALAPPDATA%\Programs\Halyard, you can also run this in
PowerShell:

  irm https://raw.githubusercontent.com/mirzaisi/halyard-mcp/main/install.ps1 | iex

It checks the new zip, closes Halyard's window and background program, replaces
the programs and leaves the data folder as it is. Then reopen your AI apps.

By hand: close your AI apps and the Halyard window, end halyard-daemon.exe in
Task Manager (Details tab), then unpack the new zip over this folder and replace
the files. The data folder stays as it is.


6. UNINSTALL

If you installed with Halyard-Setup: Windows Settings > Apps > Installed apps >
Halyard > Uninstall. It keeps your saved chats unless you tick "Also delete my
saved chats" and answer Yes when it asks once more.

For this zip:

  bin\halyard.exe uninstall

removes Halyard from your AI apps and turns off start at login. It keeps your
archive. Then close your AI apps, end halyard-daemon.exe in Task Manager and
delete the bin folder.

Deleting the whole Halyard folder also deletes your archive (the data folder)
for good.


Source, documentation and the security policy are in the project's repository,
https://github.com/mirzaisi/halyard-mcp. The source of this version is its tag,
v{{VERSION}}.
