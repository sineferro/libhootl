# Tools for images of firmware

Small programs that look into an image of firmware and change it. Each works at an offset within a whole image, refuses before
it writes, and needs neither root nor a mount. All but `initrd` keep the size of the image. They are generic: nothing in them
knows a product.

| Program | What it is for |
|---|---|
| [`fdt`](#fdt) | Finds the device trees in an image, prints them, and changes them without another size |
| [`fit`](#fit) | Lists, extracts and replaces the members of a flattened image tree, and makes their hashes right |
| [`flash`](#flash) | Hashes, copies and replaces regions of an image, can look first at what is there, and makes an image of files |
| [`imgfs`](#imgfs) | Lists and copies files out of squashfs and ext4, and finds, cuts out and makes partitions |
| [`initrd`](#initrd) | Lists, unpacks and makes the first root file system of a Linux kernel, and puts files behind one |
| [`jed`](#jed) | Reads JEDEC files, which have the fuses of programmable logic, and checks them |
| [`kernel`](#kernel) | Prints the symbols and functions of a kernel, a kernel module or another ELF file |
| [`pe`](#pe) | Prints the heads of PE files, such as those of UEFI, and finds all that are in an image |
| [`survey`](#survey) | Tells what is where in an image or a dump of memory of which nothing is known, and finds texts in it |
| [`ubootenv`](#ubootenv) | Prints and changes the variables of U-Boot, and makes their checksum right |
| [`uefi`](#uefi) | Prints the regions, volumes, files and variables in the image of a BIOS, and extracts a file |

[The releases](https://github.com/sineferro/libhootl/releases) whose name begins with `tools/` have an archive with all the
programs, for Linux and macOS, on amd64 and arm64. Or install one with Go 1.27:

```
go install github.com/sineferro/libhootl/tools/ubootenv@latest
```

In a checkout of the repository, `go install ./ubootenv` in this directory builds it with the library beside it, and
`go install ./...` all of them. The sessions below need that, as many make their image with `flash`, and some with `fdt`.

## What they have in common

- `--in` is the image, `--at` where a part of it begins, and `--size` how long the part is. Sizes and offsets are decimal, or
  hexadecimal after `0x`.
- What changes an image needs either `--out` with a new file, or `--in-place`. A file that exists is never written over by
  `--out`. With `--in-place` a new file takes the place of the image once it is whole. So neither is ever half written.
- So the directory of the image has to have room for another, in which holes are filled up. The new file has the mode of the
  image, also if nobody may write that. Another name of the image (a hard link) keeps the old bytes. A symbolic link is followed.
- `--backup` with a new file keeps the bytes that a change overwrites, and says how [`flash`](#flash) puts them back. `initrd`
  does not have it.
- `--json` prints for a script what a command prints for people otherwise.
- The exit code is 0 if it is done. It is 1 if the image does not allow it: the image is damaged, does not have what was asked
  for, or has no room. It is 2 if the command line is wrong, or a file that it names cannot be read or written. It is 130 if a
  signal ended it, as Ctrl-C does. After any of these but 0 no file was changed, and what was half written is gone.
- No program makes or renews a signature.

## ubootenv

It reads and changes the environment of U-Boot: names with values, and a checksum before them. Make an image to try it on, of 256
KiB as flash memory is after it was erased, and put variables at 64 KiB:

```
$ head -c 262144 /dev/zero | tr '\0' '\377' > flash.img
$ ubootenv set --new --in flash.img --at 0x10000 --size 0x1000 --in-place bootdelay=2 'bootcmd=run kernel'
$ ubootenv list --in flash.img --at 0x10000 --size 0x1000
bootdelay=2
bootcmd=run kernel
```

Change one, delete another, and write the result to a new image:

```
$ ubootenv set --in flash.img --at 0x10000 --size 0x1000 --out new.img bootdelay=0
$ ubootenv delete --in new.img --at 0x10000 --size 0x1000 --in-place bootcmd
$ ubootenv get --in new.img --at 0x10000 --size 0x1000 bootdelay
0
```

Put a word behind the present value of a variable, or before it with `--prepend`:

```
$ ubootenv set --append --in flash.img --at 0x10000 --size 0x1000 --in-place 'bootcmd=|| reset'
$ ubootenv get --in flash.img --at 0x10000 --size 0x1000 bootcmd
run kernel || reset
```

Many boards keep the variables twice. Then give the place of the other copy with `--redundant`. The copy that U-Boot would take is
the one that is read, and a change is written to both:

```
$ ubootenv set --new --in flash.img --at 0x20000 --size 0x1000 --redundant 0x21000 --in-place bootdelay=1
$ ubootenv get --in flash.img --at 0x20000 --size 0x1000 --redundant 0x21000 bootdelay
1
```

If the checksum does not hold, U-Boot takes the variables that are built into it, and so nothing is there to be changed. `--new`
begins with none, so the built-in ones are lost to U-Boot from then on.

A change writes all variables anew, as U-Boot reads them: an entry without `=` is not kept, and of several of the same name only
the last value is.

## fdt

It reads and changes flattened device trees, which describe hardware to a kernel. Make an image to try it on, with a tree at 4
KiB:

```
$ fdt new --size 1024 --out tree
$ fdt set / model '"a board"' --in tree --in-place
$ fdt add /chosen --in tree --in-place
$ fdt set /chosen bootargs '"console=ttyS0"' --in tree --in-place
$ head -c 4096 /dev/zero > flash.img
$ cat tree /dev/zero | head -c 8192 >> flash.img
```

Find the tree, and print it:

```
$ fdt find --in flash.img
0x1000 1024
$ fdt list --in flash.img --at 0x1000
/
    model = "a board"
/chosen
    bootargs = "console=ttyS0"
```

Change it where it is. Values are written as in the source of a device tree: `"a", "b"` for strings, `<1 0x2>` for numbers of 32
bits, `[00 ff]` for bytes.

```
$ fdt set /chosen bootargs '"console=ttyS0,115200 quiet"' --in flash.img --at 0x1000 --out new.img
$ fdt set /chosen timeout '<5>' --in new.img --at 0x1000 --in-place
$ fdt get /chosen bootargs --in new.img --at 0x1000
"console=ttyS0,115200 quiet"
$ fdt get /chosen timeout --in new.img --at 0x1000
<0x5>
```

A node is also found by what it is compatible with, or by the address of its registers:

```
$ fdt set / compatible '"example,board"' --in new.img --at 0x1000 --in-place
$ fdt nodes --compatible example,board --in new.img --at 0x1000
/
```

The tree keeps its size, so nothing behind it moves. What is deleted is room for more, and what does not fit in the free bytes of
the tree is refused:

```
$ fdt set /chosen seed "[$(head -c 1000 /dev/zero | od -An -v -tx1 | tr -d '\n')]" --in new.img --at 0x1000 --in-place
fdt set: new.img: fdt: the tree has no room for it
```

A compiler of device trees leaves no free bytes unless it is told to, as `dtc` is with `-p 1024`. In a tree without any, a
property can only be made smaller or deleted, and `fdt` cannot make room.

## fit

It works on a flattened image tree, in which boot loaders keep a kernel with what belongs to it. That is a device tree, so
[`fdt`](#fdt) can make one to try it on, with a kernel that is a line of text and a hash that is not made yet:

```
$ fdt new --size 1024 --out image.itb
$ for node in /images /images/kernel-1 /images/kernel-1/hash-1 /configurations /configurations/conf-1; do \
    fdt add $node --in image.itb --in-place; done
$ fdt set /images/kernel-1 type '"kernel"' --in image.itb --in-place
$ fdt set /images/kernel-1 data '"kernel 1.0"' --in image.itb --in-place
$ fdt set /images/kernel-1/hash-1 algo '"sha256"' --in image.itb --in-place
$ fdt set /configurations default '"conf-1"' --in image.itb --in-place
$ fdt set /configurations/conf-1 kernel '"kernel-1"' --in image.itb --in-place
$ fit list --in image.itb
member kernel-1: 11 bytes, type kernel
    hash sha256: wrong
configuration conf-1, the default
    kernel: kernel-1
```

Replace the kernel. Its hashes are made for the new data. With `--pad` a smaller member keeps its size:

```
$ echo '1.1' > kernel
$ fit replace kernel-1 kernel --pad --in image.itb --out new.itb
$ fit list --in new.itb
member kernel-1: 11 bytes, type kernel
    hash sha256: right
configuration conf-1, the default
    kernel: kernel-1
$ fit extract kernel-1 --in new.itb --out is && head -n 1 is
1.1
```

A larger one moves what is behind it, and that has to be asked for:

```
$ echo 'kernel 1.2, which is longer' > kernel
$ fit replace kernel-1 kernel --in new.itb --in-place
fit replace: new.itb: kernel-1 has 11 bytes, and not 28. --move moves what is behind it in the tree
$ fit replace kernel-1 kernel --move --in new.itb --in-place
```

- The data of a member may also be behind the tree. It may then grow up to the next member, and with `--move` the members behind
  it make room. `--size` says how far the region of the image tree goes, as the image does not.
- Data goes in and comes out as it is: `fit` neither compresses nor encrypts. `extract` refuses data whose hash is wrong, unless
  `--damaged` is given.
- `fit` makes no signature and checks none. If one is over a member that is replaced, it no longer holds, and `fit` names it:

```
$ fdt add /configurations/conf-1/signature-1 --in new.itb --in-place
$ fit replace kernel-1 kernel --in new.itb --out signed.itb
the signature /configurations/conf-1/signature-1 no longer holds
```

## flash

It works on regions of an image, whatever is in them. Make an image to try it on, as large as a chip, with a file at an offset.
The rest is as erased memory is:

```
$ printf 'version 1.0' > old
$ flash build --size 4096 --out flash.img 0x100=old
$ flash sum --in flash.img --at 0x100 --size 16
1f3b7197482a6dd8f37fe6e75463bc487a253093905f47129813a90b0b332e26
```

Replace what is there, but only if it is what you think. The hash is of the whole region, and `--expect-bytes` is for its first
bytes:

```
$ printf 'version 2.0' > new
$ flash sum --in flash.img --at 0x100 --size 16 > sum
$ flash put new --in flash.img --at 0x100 --size 16 --expect-sha256 "$(cat sum)" --in-place
$ flash cut --in flash.img --at 0x100 --size 11 --out is && cat is
version 2.0
$ flash put new --in flash.img --at 0x100 --expect-bytes 76657273696f6e2031 --in-place
flash put: flash.img: the region does not begin with the bytes of --expect-bytes
```

The image never gets longer or shorter, whatever the size of the file. Its size is looked at before and after the write:

```
$ flash put new --in flash.img --at 4090 --in-place
flash put: flash.img has 4096 bytes, and not 11 from 4090 on
```

Keep what a change overwrites. The program says how to put it back, whichever of them made the change:

```
$ cp flash.img before.img
$ flash put old --in flash.img --at 0x200 --in-place --backup kept
to undo it: flash put kept --at 0x200 --in flash.img --in-place
$ flash put kept --at 0x200 --in flash.img --in-place && cmp flash.img before.img
```

## imgfs

It copies files out of a file system in an image, without mounting it and so without being root.

It needs `mksquashfs` to make the image.

Make a file system, and an image of a disk with it in a partition:

```
$ mkdir -p tree/etc && echo hello > tree/etc/motd && chmod -R go=rX tree
$ mksquashfs tree root.sqfs -quiet -no-progress -all-root
$ imgfs build --size 0x400000 --blkdevparts 'disk:64K@1M(boot),-@2M(root)' --out disk.img root=root.sqfs
```

The partitions are written as a Linux kernel gets them in its parameter `blkdevparts`. A disk that has a partition table needs no
list, and `build --gpt` writes such a table:

```
$ imgfs parts --in disk.img --blkdevparts 'disk:64K@1M(boot),-@2M(root)'
1 at 0x100000, 65536 bytes: boot
2 at 0x200000, 2097152 bytes: root
$ imgfs build --size 0x800000 --blkdevparts 'disk:64K@1M(boot),2M@2M(root)' --gpt --out gpt.img root=root.sqfs
$ imgfs parts --in gpt.img
1 at 0x100000, 65536 bytes: boot
2 at 0x200000, 2097152 bytes: root
```

Look into the file system, and copy one file out, or a whole partition:

```
$ imgfs list etc --part root --in gpt.img
-rw-r--r-- 0:0        6 etc/motd
$ imgfs get etc/motd --part root --in gpt.img --out motd && cat motd
hello
$ imgfs cut root --in gpt.img --out root.part
$ imgfs list /etc/motd --in root.part
-rw-r--r-- 0:0        6 etc/motd
```

- `extract` copies all files into a new directory, and writes nothing outside of it, whatever names and links say. It needs no
  root, so it leaves out devices and does not keep owners, and it says how many entries it left out.
- `--at` is where the disk or the file system begins, if there is something before it. `parts` prints offsets from there, and
  [`flash`](#flash) puts something into a partition at such an offset.
- It does not read a squashfs that is compressed with lz4, nor ext2 and ext3. Of ext4 it does not read those with inodes of 128
  bytes, as older programs made small ones, nor those with the feature `inline_data`. It does not write into file systems.
- In an ext4, a directory with thousands of files takes seconds or longer, as each file is looked up in the whole of it.
- If the first partition table is damaged or erased, it takes the one at the end of the image, and says so.
- A file system that is cut short is refused, and so is a damaged one if the damage shows.

## initrd

It works on what a Linux kernel unpacks as its first root file system: cpio archives one after the other, each compressed by
itself or not at all. Make one to try it on:

```
$ mkdir -p files/etc && echo old > files/etc/motd && ln -s etc/motd files/motd && chmod -R go=rX files
$ initrd build --from files --out initrd.img
$ initrd list --in initrd.img
part 0 at 0x0, 488 bytes, compression none
drwxr-xr-x 0:0        0 etc
-rw-r--r-- 0:0        4 etc/motd
lrwxrwxrwx 0:0        8 motd -> etc/motd
```

Put another directory behind it. A kernel unpacks that later, so its files take the place of those before. What was there keeps
its bytes:

```
$ mkdir -p more/etc && echo new > more/etc/motd && chmod -R go=rX more
$ initrd append --in initrd.img --from more --compress xz --out new.img
$ initrd list --in new.img
part 0 at 0x0, 488 bytes, compression none
drwxr-xr-x 0:0        0 etc
-rw-r--r-- 0:0        4 etc/motd
lrwxrwxrwx 0:0        8 motd -> etc/motd
part 1 at 0x1e8, 148 bytes, compression xz with crc32
drwxr-xr-x 0:0        0 etc
-rw-r--r-- 0:0        4 etc/motd
$ initrd extract --in new.img --out root
$ cat root/motd
new
```

Or replace a single file, or add one. Every other entry keeps its bytes, and the file its mode and owner:

```
$ echo newer > motd
$ initrd put etc/motd=motd etc/issue=motd --in initrd.img --size 1024 --out put.img
$ initrd extract --in put.img --out put && cat put/etc/issue
newer
```

- `--compress` is `none`, `gzip`, `zstd` or `xz`. With `xz` the check is CRC32 and the only filter is LZMA2, as a kernel may
  refuse others. `list` prints the check of what is there. The kernel has to be built with the compression that you take.
  Without a checksum, as `list` then says, damage does not show.
- A part is what is compressed in one piece. Frames of zstd that follow one another directly are one part, and `put` makes one
  frame of them.
- `--size` puts zero bytes behind the image, for a region that has to be full. A kernel skips them.
- `put` and `append` use the zero bytes at the end of an image as room, and keep its size while there is enough. Otherwise the
  image gets another size, unless `--size` says which it has to have.
- The same directory always gives the same bytes: everything belongs to root, and has no time.
- `extract` makes a new directory, and writes nothing outside of it, whatever names and links say. It needs no root, so it leaves
  out devices and does not keep owners, and it says how many entries it left out. Directories get the owner's rights, as they
  could not be filled otherwise, so an archive made of the result may differ in that.
- If a name comes again, `extract` does as a kernel: a file gets the new data under all its names, and something of another kind
  is replaced. A directory that is not empty is not replaced: `extract` refuses that, and a kernel leaves the new entry out. A
  kernel also leaves out what has no entry for its directory before it. That is unpacked, and the program says so.
- lz4, lzo, lzma and bzip2 are recognized, and refused.

## jed

It reads the files of the standard JESD3, with which programmable logic is programmed. Make one to try it on:

```
$ printf '\002A counter*\nNOTE DEVICE: some chip*\nNOTE PINS clock:1 reset:2*\nQF20*\nF0*\n' > counter.jed
$ printf 'L0000\n1010101010\n1111000011\n*\nC009E*\n\0030000' >> counter.jed
$ jed show --in counter.jed
design: A counter
note: DEVICE: some chip
note: PINS clock:1 reset:2
fuses: 20, 0 where they are not listed
  from 0 on: 20 in 2 rows of 10
fuse checksum: 009E, right
transmission checksum: none, and it is 1B05
$ jed check --in counter.jed
$ sed s/1010101010/1010101011/ counter.jed > bad.jed
$ jed check --in bad.jed
jed check: bad.jed: the fuse checksum is 00A0, and the file says 009E
```

- The notes are printed as they stand. Programs write into them what the standard has no field for, such as the names of the pins.
- There are two checksums: one of the fuses, and one of all that is sent. The second is seldom right after a file was copied
  between systems that end lines in another way. If it is 0000, the file has none.
- `check` is for scripts: it prints nothing if all is right, and ends with 1 otherwise. A file is damaged too if it does not say
  how many fuses there are, or if something else than four digits stands where the second checksum belongs.

## kernel

It reads ELF files, such as kernel modules, and flat images of a Linux kernel. Any program of Go for arm64 is good to try it on:
build one with `GOARCH=arm64 go build -o prog`, and then `kernel disassemble main.main --in prog` prints its first function.

The very small module of this session is made byte by byte, only so that all that follows can be shown:

```
$ head -c 888 /dev/zero > module.ko
$ for piece in '0x0:\x7fELF\x02\x01\x01' '0x10:\x01\0\xb7\0\x01' '0x20:@' '0x28:\xb8\x01' \
    '0x34:@\x008\0\x02\0@\0\x07\0\x06\0\x01' '0x48:\xb0' '0x60:\x10' '0x78:\x01' '0x80:\xc0' '0x98:\x10' \
    '0xb3:\x90\0\0\0\x91\0\0\0\x94\xc0\x03_\xd6' '0xe8:\x01\0\0\0\x10\0\x01' '0xf8:\x10' '0x100:\x06\0\0\0\x10' \
    '0x118:\x0d\0\0\0\0\0\x02\0\x08' '0x131:init\0printk\0message' '0x150:\x13\x01\0\0\x03' '0x160:\x04' \
    '0x168:\x15\x01\0\0\x03' '0x178:\x08' '0x180:\x1b\x01\0\0\x02' '0x191:.text\0.data\0.symtab\0.strtab\0.rela.text' \
    '0x1f8:\x01\0\0\0\x01\0\0\0\x06' '0x210:\xb0' '0x218:\x10' '0x238:\x07\0\0\0\x01\0\0\0\x03' '0x250:\xc0' '0x258:\x10' \
    '0x278:\x0d\0\0\0\x02' '0x290:\xd0' '0x298:`' '0x2a0:\x04' '0x2b0:\x18' '0x2b8:\x15\0\0\0\x03' '0x2d0:0\x01' \
    '0x2d8:\x15' '0x2f8:\x1d\0\0\0\x04' '0x310:H\x01' '0x318:H' '0x320:\x03\0\0\0\x01' '0x330:\x18' '0x338:\x01\0\0\0\x03' \
    '0x350:\x90\x01' '0x358:('; do \
    printf "${piece#*:}" > piece; flash put piece --in module.ko --at "${piece%%:*}" --in-place; done
```

Print its symbols, with the letters of `nm`:

```
$ kernel symbols --in module.ko
0000000000000000 U printk
.text+0x0 T init
.data+0x8 d message
```

Print a function. Behind a semicolon is what an instruction calls, or whose address it takes:

```
$ kernel disassemble init --in module.ko
0: 90000000 adrp x0, 0x0 ; message
4: 91000000 add x0, x0, #0x0 ; message
8: 94000000 bl 0x8 ; printk
c: d65f03c0 ret
```

- `symbols` finds the names of a Linux kernel also if it is a flat image, or an ELF file without symbols, in the table kallsyms.
  The kernel must not be compressed: `survey` shows where the compressed part begins, and `flash cut` copies it for `zstd -d` or
  the like. Some kernels have no address in the table. Then the addresses are offsets in the image.
- It has been tried on tables as the kernels 3.10 to 7.3 make them, for 32 and 64 bits. If it does not know the table of a
  kernel, or that has fewer than 257 names, it says that there is none that it understands.
  [vmlinux-to-elf](https://github.com/marin-m/vmlinux-to-elf) then may, and makes an ELF file of a kernel.
- `disassemble` knows arm and arm64. A function whose name is there more than once is chosen by its address, as `symbols` prints
  it. `--at` has to be the first byte of a flat kernel. One for arm does not say what it is: give `--arch arm`. It may also be
  in Thumb code, which the program does not know, and in a flat kernel does not see.
- A name is that of the last symbol before an address, with the distance from it. An address made by several instructions is
  followed in the order of the code, and not along its jumps. After a call only the registers that it keeps are still known.
- Instructions newer than the disassembler, such as the atomic ones of Armv8.1, are printed as `.word`.
- For a whole ELF file, binutils do more: `nm` with the versions of symbols, `readelf -rW` for relocations, and `objdump -d` for
  all functions, if it was built for the processor.

## pe

It reads the heads of files of the form PE/COFF, which the programs and drivers of UEFI have. If you have QEMU, you
have some, packed in the firmware for UEFI that comes with it (`edk2-*.fd`, or `OVMF_CODE.fd` of your distribution):
`uefi extract DxeCore --section pe32 --in edk2-x86_64-code.fd --out dxe.efi` copies one out, and `pe show --in dxe.efi` prints it.

The image of this session, with a small file at 16 KiB, is made byte by byte, only so that all that follows can be shown:

```
$ head -c 65536 /dev/zero > flash.img
$ for piece in '0x4000:MZ' '0x403c:@\0\0\0PE\0\0d\xaa\x01' '0x4054:\xa8\0"\0\x0b\x02' '0x4068:\x10\x02' \
    '0x4091:\x04\0\0\0\x02' '0x409c:\x0b' '0x40c4:\x07' \
    '0x40f8:@\x02\0\0\x1c\0\0\0.text\0\0\0\0\x02\0\0\0\x02\0\0\0\x02\0\0\0\x02' '0x4124:\x20\0\0`' \
    '0x424c:\x02\0\0\0)\0\0\0`\x02\0\0`\x02' \
    '0x4260:RSDS\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x01\0\0\0/build/Hello.dll'; do \
    printf "${piece#*:}" > piece; flash put piece --in flash.img --at "${piece%%:*}" --in-place; done
```

List all that the image has. The last column is the name of the module, from its debug record:

```
$ pe list --in flash.img
0x4000      0x400     UEFI driver, aarch64: Hello
$ pe show --in flash.img --at 0x4000
UEFI driver for aarch64, 0x400 bytes, and 0x400 when it is loaded
base 0x0, entry 0x210, stamp 0x00000000
section .text    r-x offset 0x200 size 0x200, address 0x200 size 0x200
debug CodeView: offset 0x260, address 0x260, size 0x29
  /build/Hello.dll, id 04030201-0605-0807-090a-0b0c0d0e0f10, age 1
```

- In a dump of memory a module lies as it was loaded, with its sections at their addresses. The program sees that by the debug
  record, and says so.
- The size of a file is with its table of symbols, if it has one. If the file goes past the end of the image, a line that begins
  with `!` says so. For one whole file `objdump -x` tells more.
- It does not see what is packed. Get that out first, such as with `uefi extract`. Nor does it read the short form TE, which
  modules of the first stage of UEFI may have.

## survey

It takes the first look at a file: which parts are empty, which are text, code or compressed, and what begins where. Make an
image to try it on, of 64 KiB, with a device tree, the version of a kernel and some text in it:

```
$ head -c 65536 /dev/zero | tr '\0' '\377' > flash.img
$ fdt new --size 1024 --out tree && fdt set / model '"a board"' --in tree --in-place
$ flash put tree --in flash.img --at 0x4000 --in-place
$ printf 'Linux version 6.1.0 (me@here) #1 SMP' > version && seq 3000 > numbers
$ flash put version --in flash.img --at 0x6004 --in-place
$ flash put numbers --in flash.img --at 0x8000 --in-place
$ survey list --in flash.img
0x0          0x4000      erased
0x4000       0x400       data: entropy 0.3
0x4000       0x400         device tree: 1 node, a board
0x4400       0x1c04      erased
0x6004       0x24        text: entropy 4.3
0x6004       0x24          Linux version: 6.1.0 (me@here) #1 SMP
0x6028       0x1fd8      erased
0x8000       0x3645      text: entropy 3.2
0xb645       0x49bb      erased
```

Each line has an offset, a size, and what is there. First come the stretches that are alike: `erased` (0xff), `zero`, `filled`
with another byte, `text`, `data`, and `dense`. The entropy tells how much is in a byte, up to 8 bits. Code has about 6, and what
is compressed or encrypted nearly 8, which is `dense`.

Below a stretch, further to the right, is what begins in it, with its size if its head says that. It knows device trees and the
FIT images that are made of them, U-Boot images, squashfs, cramfs, ext2 to ext4, GPT, cpio, gzip, bzip2, lz4, xz, zstd, lzma,
ELF, PE, UEFI volumes, the flash descriptors of Intel, and the versions of Linux kernels. If many of a kind follow one another,
only `--all` prints each. If the size reaches past the end of the image, or a part is damaged that the program looks at, the line
says so. `binwalk` knows many more formats, such as UBI and JFFS2, and unpacks what it finds.

Look for texts, or for bytes in hexadecimal digits, all in one pass:

```
$ survey find --in flash.img --text version --hex d00dfeed
version: 1
0x600a
d00dfeed: 1
0x4000
```

- It reads the file once, however large it is, and takes about 20 MiB of memory. Only archives and device trees are read again.
- What begins like something may still be there by chance, or be damaged further on. Give the offset to the program that knows
  more: `fdt --at`, `initrd --in` with the part that `flash cut` copied, and so on.
- The entropy is taken of blocks of 4 KiB, and of more if the file is larger than 16 MiB. What is smaller than a block does not
  show, but the ends of what is erased, zero or filled are exact.

## uefi

It reads the image of a BIOS. If you have QEMU, you have some: the firmware for UEFI that comes with it (`edk2-*.fd`, or
`OVMF_CODE.fd` of your distribution). `uefi list --in` with one of these prints a hundred files and more.

The small one of this session has a flash descriptor, a volume with one file at 32 KiB, and a store with one variable at 48 KiB.
It is made byte by byte, only so that all that follows can be shown:

```
$ head -c 65536 /dev/zero | tr '\0' '\377' > bios.img
$ for piece in '0x10:Z\xa5\xf0\x0f\x03\0\x04\x04\x08\x02\0\0' \
    '0x30:\0\0\x0c\0' \
    '0x40:\0\0\0\0\x08\0\x0f\0\x01\0\x07\0\xff\x7f\0\0\xff\x7f\0\0' \
    '0x80:\0\x03\x20\0\0\x05@\0' \
    '0x8000:\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0x\xe5\x8c\x8c=\x8a\x1cO\x995\x89a\x85\xc3-\xd3\0\x10\0\0\0\0\0\0_FV' \
    '0x802b:H\0\x08\0\0H\0R\xdd\0\0\0\x02@\0\0\0@\0\0\0\0\0\0\0\0\0\0\0\x11\x11\x11\x11""33DUfw\x88\x99\xaa\xbb' \
    '0x8058:\xcd\xaa\x07\0B\0\0\xf8\x0c\0\0\x10MZ-Hello\x10\0\0\x15H\0e\0l\0l\0o\0\0\0\x0e\0\0\x14\x01\x001\0.' \
    '0x8085:\x002\0\0\0' \
    '0xc000:\x166\xcf\xddu2dA\x98\xb6\xfe\x85p\x7f\xfe}\0\x10\0\0Z\xfe\0\0\0\0\0\0\xaaU?\0\x07\0\0\0\x0a\0\0\0' \
    '0xc028:\x03\0\0\0\x11\x11\x11\x11""33DUfw\x88\x99\xaa\xbbL\0a\0n\0g\0\0\0eng'; do \
    printf "${piece#*:}" > piece; flash put piece --in bios.img --at "${piece%%:*}" --in-place; done
$ uefi regions --in bios.img
0x0          0x1000      descriptor
0x8000       0x8000      BIOS
0x1000       0x7000      ME
BIOS reads descriptor, BIOS
BIOS writes BIOS
ME reads descriptor, ME
ME writes ME
```

A master of the flash memory may read and write only what the descriptor lets it. Print the volumes and what is in them, and
copy the program out of a file, which you name by its GUID or its name:

```
$ uefi list --in bios.img
0x8000      0x1000     volume, 8c8ce578-8a3d-4f1c-9935-896185c32dd3, 0xf70 free
0x8048      0x42         driver, 11111111-2222-3333-4455-66778899aabb, Hello, version 1.2
$ uefi extract Hello --section pe32 --in bios.img --out hello.efi && cat hello.efi
MZ-Hello
```

Print the variables, with the attributes, the size of the value and the name of each. `--json` prints the values too:

```
$ uefi variables --in bios.img
store at 0xc000, 0x1000 bytes, UEFI
11111111-2222-3333-4455-66778899aabb 0x07      3 Lang
```

- `list` finds volumes at any offset in any file. `--at` and `--size` keep it to a part, such as a volume that `survey` found.
- What is packed with LZMA is unpacked, and what is in it has `-` for its offset. What is packed in another way is named, but not
  read: the compression of the UEFI specification, Brotli, and LZMA with a filter for x86.
- If something is damaged, a line that begins with `!` says so, and the list goes on at the next file that is whole.
- `variables` reads the stores of the open implementation of UEFI, and those of the form NVAR. `--all` prints old values too.
  Behind damage it goes on at the next variable, and a line with `!` says so. The firmware itself may stop there.
- To change an image, take `utk` of [fiano](https://github.com/linuxboot/fiano): it inserts, replaces and removes files, and makes
  the volume anew. It wants an image that is whole: if the size of one file is damaged, it lists nothing. `UEFIExtract` of
  [UEFITool](https://github.com/LongSoft/UEFITool) unpacks what is packed in the other ways.

## Licences

The programs are under the BSD-3-Clause licence of the repository. These are the modules of others that they link on Linux. A
test compares the list with what is linked. `go tool release licenses` of
[the library](https://github.com/sineferro/libhootl/blob/main/docs/guides/release.md) prints the texts.

| Module | Licence | Programs |
|---|---|---|
| `github.com/anchore/go-lzo` | MIT | `imgfs` |
| `github.com/diskfs/go-diskfs` | MIT | `imgfs` |
| `github.com/google/uuid` | BSD-3-Clause | `imgfs` |
| `github.com/klauspost/compress` | BSD-3-Clause, Apache-2.0 and MIT | `imgfs`, `initrd` |
| `github.com/pierrec/lz4/v4` | BSD-3-Clause and BSD-2-Clause | `imgfs` |
| `github.com/pkg/xattr` | BSD-2-Clause | `imgfs` |
| `github.com/spf13/cobra` | Apache-2.0 | `fdt`, `fit`, `flash`, `imgfs`, `initrd`, `jed`, `kernel`, `pe`, `survey`, `ubootenv`, `uefi` |
| `github.com/spf13/pflag` | BSD-3-Clause | `fdt`, `fit`, `flash`, `imgfs`, `initrd`, `jed`, `kernel`, `pe`, `survey`, `ubootenv`, `uefi` |
| `github.com/ulikunitz/xz` | BSD-3-Clause | `imgfs`, `initrd`, `survey`, `uefi` |
| `golang.org/x/arch` | BSD-3-Clause | `kernel` |
| `golang.org/x/sys` | BSD-3-Clause | `imgfs` |
