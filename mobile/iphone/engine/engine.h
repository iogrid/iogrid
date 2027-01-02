// The way to a home (main.go), for Swift. What goes in and out is JSON; an answer is given back with iogridVPNFree.
#ifndef IOGRID_ENGINE_H
#define IOGRID_ENGINE_H

#include <stdint.h>

// A number for the tunnel, or less than 0: -1 the settings, -2 the device, -3 WireGuard.
extern int iogridVPNStart(const char *settings, int descriptor);
// The phone is in another network now.
extern void iogridVPNMoved(int number);
extern char *iogridVPNStatus(int number);
extern void iogridVPNStop(int number);
extern void iogridVPNFree(char *text);

#endif
