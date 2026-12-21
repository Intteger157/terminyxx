//go:build darwin

#import <Cocoa/Cocoa.h>
#include "_cgo_export.h"

void installFullscreenFix(uintptr_t callback) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSNotificationCenter *nc = [NSNotificationCenter defaultCenter];
		NSOperationQueue *main = [NSOperationQueue mainQueue];
		[nc addObserverForName:NSWindowWillEnterFullScreenNotification object:nil queue:main
			usingBlock:^(NSNotification *n) {
				NSWindow *w = n.object;
				if (w.toolbar != nil) {
					w.toolbar.visible = NO;
				}
			}];
		[nc addObserverForName:NSWindowDidEnterFullScreenNotification object:nil queue:main
			usingBlock:^(NSNotification *n) {
				NSWindow *w = n.object;
				if (w.toolbar != nil) {
					reportFullscreenChange(callback, 1);
				}
			}];
		[nc addObserverForName:NSWindowDidExitFullScreenNotification object:nil queue:main
			usingBlock:^(NSNotification *n) {
				NSWindow *w = n.object;
				if (w.toolbar != nil) {
					w.toolbar.visible = YES;
					reportFullscreenChange(callback, 0);
				}
			}];
	});
}
