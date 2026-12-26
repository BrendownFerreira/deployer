# Install

`deployer` is a single program for Windows and Linux, on x64 and ARM64. Pick one of the ways below.

- [With Go](#with-go)
- [Windows](#windows)
- [Linux](#linux)
- [Updating](#updating)
- [Beta versions](#beta-versions)

## With Go

With Go 1.27.5 or newer:

```sh
go install github.com/BrendownFerreira/deployer/cmd/deployer@latest
deployer version
```

If the terminal does not find `deployer`, add Go's program folder to your `PATH`. It is the one printed by `go env GOBIN`, or the `bin` folder inside `go env GOPATH` when the first is empty.

Version `v0.2.0` installed this way calls itself `dev`. It works, but never tells you about new versions. Later versions show their number.

## Windows

1. From the [latest release](https://github.com/BrendownFerreira/deployer/releases/latest), download `checksums.txt` and the zip for your computer: `windows_amd64` for most, `windows_arm64` for ARM.
2. In PowerShell, go to the download folder and set the name of the file you got:

   ```powershell
   $zip = "deployer_0.2.0_windows_amd64.zip"
   ```

3. Check the download. This must print `True`:

   ```powershell
   (Get-Content checksums.txt) -contains "$((Get-FileHash $zip).Hash.ToLower())  $zip"
   ```

4. Extract it and add the folder to your `PATH`:

   ```powershell
   $bin = "$env:LOCALAPPDATA\Programs\deployer"
   Expand-Archive $zip -DestinationPath $bin -Force
   $path = [Environment]::GetEnvironmentVariable("Path", "User")
   if (($path -split ";") -notcontains $bin) { [Environment]::SetEnvironmentVariable("Path", "$path;$bin", "User") }
   ```

5. Open a **new** terminal and run `deployer version`.

## Linux

1. From the [latest release](https://github.com/BrendownFerreira/deployer/releases/latest), download `checksums.txt` and the archive for your computer: `linux_amd64` for most, `linux_arm64` for ARM.
2. In the download folder, set the name of the file you got:

   ```sh
   file=deployer_0.2.0_linux_amd64.tar.gz
   ```

3. Check the download. This must print `OK`:

   ```sh
   sha256sum --check --ignore-missing checksums.txt
   ```

4. Extract and install it:

   ```sh
   tar -xzf "$file" deployer
   sudo install -m 0755 deployer /usr/local/bin/deployer
   deployer version
   ```

   Without `sudo`, use `install -D -m 0755 deployer ~/.local/bin/deployer`, if that folder is in your `PATH`.

## Updating

Install the new version over the old one, the same way you installed it. Read the [changelog](../CHANGELOG.md) first when the second number changes, as from 0.2 to 0.3.

`deployer` never updates itself. It tells you when there is a new version, in one line after `plan`, `push` or `pull`:

```
deployer v1.4.0 disponível (você usa v1.2.0): https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0
```

"v1.4.0 is available (you use v1.2.0)." To ask right now, run `deployer version --check`; `atualizado` means you are up to date.

### What the update check sends

One request to GitHub's public API (`api.github.com`), carrying only the `deployer` version. The answer is kept for 24 hours; after a failure, the next command tries again. Nothing about your project or your servers is sent. As with any request, GitHub sees your IP address.

The check waits 2 seconds at most, and a failure is ignored. `validate` also does it, only when the config has a field this version does not know.

The last answer is kept in `%LOCALAPPDATA%\deployer\update.json` on Windows, or `~/.cache/deployer/update.json` on Linux (or `$XDG_CACHE_HOME/deployer/`).

The check is skipped when the `CI` variable is set. To always turn it off, set `DEPLOYER_NO_UPDATE_CHECK=1`. `deployer version --check` still asks, because you told it to.

## Beta versions

Betas have a suffix, such as `v0.3.0-beta.1`, and are marked *Pre-release* on the [releases page](https://github.com/BrendownFerreira/deployer/releases). `@latest` and the update notice ignore them.

With Go, this installs the newest version, beta or stable. Run it again to update.

PowerShell:

```powershell
go install "github.com/BrendownFerreira/deployer/cmd/deployer@$((go list -m -versions github.com/BrendownFerreira/deployer).Split(' ')[-1])"
```

Linux:

```sh
go install "github.com/BrendownFerreira/deployer/cmd/deployer@$(go list -m -versions github.com/BrendownFerreira/deployer | awk '{print $NF}')"
```

A version published a few minutes ago may take a while to appear. To choose one yourself, write its number:

```sh
go install github.com/BrendownFerreira/deployer/cmd/deployer@v0.3.0-beta.1
```

Or download its files from the releases page and follow the steps above. A beta can be older than the current stable version: check the date before installing.

To leave the beta, install the stable version again. Read the [changelog](../CHANGELOG.md) before going back to an older version, because some changes are not safe to undo.
