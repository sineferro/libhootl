# Devices for a machine in QEMU

A virtual machine can have devices that a program of yours plays. This guide says which package is for which, and how QEMU is told
of the device. The program and QEMU talk over a unix socket. For some devices the program listens, and for others QEMU does.

| You want | Package | QEMU's device | Who listens |
|---|---|---|---|
| A PCI Express card in a server | `pcie/vfiouser` | `vfio-user-pci` | Your program |
| A sensor, an EEPROM or another part on an I2C bus of a management controller | `qemu/devices/i2c` | `i2c-extern` | QEMU |
| A CPLD or another part on an SPI bus of a management controller | `qemu/devices/spi` | `ssi-extern` | QEMU |
| A device whose firmware the controller updates by PLDM | `qemu/devices/pldm` | `i2c-extern` and `i2c-extern-controller` | QEMU |
| To read and write such a bus as a second master | `qemu/devices/i2c` | `i2c-extern-controller` | QEMU |
| The server's chipset on the eSPI bus of an AST2600 | `qemu/devices/espi` | `espi-extern` | QEMU |
| To send IPMI to a controller as its server does | `qemu/devices/inband` | `i2c-extern-controller` for SSIF, none for KCS and BT | QEMU |
| To answer the IPMI of a server as its controller | `qemu/devices/inband` | `ipmi-bmc-extern` | QEMU |
| To control QEMU itself | `qemu/qmp` | None: it is the monitor | QEMU |

`i2c-extern`, `i2c-extern-controller` and `espi-extern` are in the builds of
[qemu-build](https://github.com/sineferro/qemu-build), and in no release of QEMU. `espi-extern` is there from 11.2.0-sineferro-4
on. `ssi-extern` is there from 11.2.0-sineferro-6 on, and so is what BT needs. The others need only QEMU: `vfio-user-pci`
is there from 10.1 on, on Linux.

## A PCI Express card

Describe the function with a `configspace.Description`: who made it, its BARs, its interrupts, its link. Then write a
`vfiouser.Device`, which has what happens when the machine reads and writes a BAR. Embed `vfiouser.Nothing` for the methods that
you do not need. The [example](../../pcie/vfiouser/example_test.go) has a whole device in a few lines.

Start the program first, as QEMU connects when it starts:

```
qemu-system-x86_64 -machine q35,memory-backend=ram -m 256M \
  -object memory-backend-memfd,id=ram,size=256M,share=on \
  -device pcie-root-port,id=slot1,chassis=1,slot=1 \
  -device '{"driver": "vfio-user-pci", "bus": "slot1", "socket": {"type": "unix", "path": "card.sock"}}'
```

The memory has to be shared. Without `share=on` the device cannot reach it.

If the program is to end while the machine runs, end the context of `Serve` and let it return. The machine then sees a device that
has gone. If the program is killed while a driver is at work, the connection is reset, and QEMU aborts on that.

## A part on an I2C bus

```
qemu-system-arm -machine ast2600-evb ... \
  -chardev socket,id=t1,path=t1.sock,server=on,wait=off \
  -device i2c-extern,chardev=t1,bus=aspeed.i2c.bus.4,address=0x48
```

Make the part, connect to the socket and serve:

```go
sensor := i2c.NewSensor()
sensor.Set(21.5)
conn, err := net.Dial("unix", "t1.sock")
if err != nil {
	return err
}
return i2c.Serve(conn, sensor)
```

Close the connection to end `Serve`. Each part has a device and a socket of its own. `Set` may be called at any time, and the
firmware reads the new value the next time that it asks. A `Device` of your own must answer at once from what it holds, because
QEMU stops the whole machine until it does.

An EEPROM of 512, 1024 or 2048 bytes answers at 2, 4 or 8 addresses that follow one another. Give each a device of QEMU's, and
serve what `Addresses` returns, in that order.

## A part on an SPI bus

```
  -chardev socket,id=cpld,path=cpld.sock,server=on,wait=off \
  -device ssi-extern,chardev=cpld,bus=ssi.1,cs=0
```

The machine may have put a flash chip at that chip select already. Those of an AST2600 leave them all out with `-nodefaults`,
and then need a `-device` for each flash chip that is wanted. Over TCP instead of a unix socket, give the chardev `nodelay=on`,
or a transfer can take some 40 ms.

A part with registers needs no code. Say which commands read and write, how many bytes an address has, and which registers there
are, with the bits that the firmware can change:

```go
part, err := spi.NewRegisters(
	spi.Layout{Read: 0x52, Write: 0x57, Address: 1, Dummy: 1},
	map[uint32]spi.Register{0x00: {Value: 0x2a}, 0x01: {Writable: 0x01}, 0x02: {}},
	func(address uint32, value byte) { writes <- write{address, value} })
```

Serve it as a part on an I2C bus, with `spi.Serve`. If a register follows something else, such as the power, call `Set` each
time that this changes, or `SetBits` if the firmware writes other bits of the same register. The function is called at each
write of the firmware, while the machine stands still, with QEMU's monitor. So hand on what takes time or asks the monitor, and
give the channel here room.

A part whose transactions have another form is a `spi.Device` of your own. The two ends of an SPI bus send at the same time, so
`Exchange` returns its byte before the part can act on the one that came. For a flash chip, take one of QEMU's own.

If the connection ends, connect again and call `Serve` again. QEMU sees the new connection when the controller next selects the
part. Until then the firmware reads the `idle-value` of the device, 0 by default. Give it the `Idle` of the part, or 0xff where
the board pulls the line up.

## A device with firmware

A device that speaks PLDM needs two of QEMU's devices on one bus, because over MCTP it answers by a write of its own:

```
  -chardev socket,id=d1,path=d1.sock,server=on,wait=off \
  -device i2c-extern,chardev=d1,bus=aspeed.i2c.bus.4,address=0x1d \
  -chardev socket,id=d1c,path=d1c.sock,server=on,wait=off \
  -device i2c-extern-controller,chardev=d1c,bus=aspeed.i2c.bus.4
```

Make a `pldm.Device`, and `Bind` it to a `Part` of your own, which has the versions. Serve it with `i2c.Serve` at the first
socket, and give `Run` a function that connects to the second. Call `Changed` each time that the part has something new. The
[example](../../qemu/devices/pldm/example_test.go) has both ends. The firmware has to know that an endpoint is on that bus, and
at which address: QEMU cannot tell it.

## The chipset

```
  -chardev socket,id=espi,path=espi.sock,server=on,wait=off \
  -device espi-extern,chardev=espi,target=/machine/soc/espi
```

Make an `espi.Host`, run `Serve` with a connection to the socket, and call `Set` each time the server's power changes. The
firmware sees the wires change in the order of a real chipset. Call `Settle` before a step that follows another, so
that the wires show each. When the connection ends, connect again and call `Serve` again. Messages that were on their way are sent
again. Of the power, the firmware sees only the state that holds then.

`Send` sends the firmware an out-of-band message, and returns once that has it in a buffer. The bytes are those of an SMBus write.
This one is for the target `0x0e`, with the command `0x30` and two bytes, of which the first is the address of the sender:

```go
err := host.Send(ctx, []byte{0x0e, 0x30, 2, 0x03, 0x01})
```

The bus has checksums of its own, so none is needed here. What the firmware sends comes to `Config.Answer`, except for the
questions that every chipset answers. That may be the answer to a `Send`, or a request, whose answer the function returns.

## The controller of a server

Start QEMU with `-chardev socket,id=bmc,path=bmc.sock,server=on,wait=off -device ipmi-bmc-extern,id=bmc0,chardev=bmc -device
isa-ipmi-kcs,bmc=bmc0`. Connect to the socket once QEMU's monitor has greeted, as a connection made earlier ends QEMU. Then call
`inband.Serve` with it and a function that answers. The software of the server finds a controller as it does on real hardware, and
each of its requests is a call of the function. Answer within 4 seconds, since QEMU answers with a timeout then. In place of
`isa-ipmi-kcs`, `smbus-ipmi` gives the server a controller on its SMBus, where an answer has at most 252 bytes of data.

## QEMU itself

Give QEMU a monitor, as with `-qmp unix:qmp.sock,server=on,wait=off`, and give the connection to `qmp.New`. Then `Run` sends a
command, and `Options` has a handler for events. A PCI card can so be plugged in while the machine runs, by `device_add`.

If your program starts the QEMU too, take `qemu/child`. It gives you the monitor without a socket on the disk, and the QEMU ends
with your program. For the systems that are not Linux, call `group.Reaper` first in your `main`.

## Without a QEMU

Most tests of a device need none. A `vfiouser.Function` can be read and written directly, a part on a bus is served on one end
of a `net.Pipe` while an `i2c.Controller` holds the other, a test calls the methods of a part on an SPI bus itself, and
`qemu/devices/espi/espitest` stands for QEMU and the firmware. `qemu/devices/inband/inbandtest` stands for a server that asks
its controller. The tests in [qemu/e2e](../../qemu/e2e) then show that a real QEMU agrees.
