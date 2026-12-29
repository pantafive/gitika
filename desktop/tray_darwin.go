package desktop

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

static NSStatusBarButton *findStatusBarButton(NSView *view) {
	if ([view isKindOfClass:[NSStatusBarButton class]]) {
		return (NSStatusBarButton *)view;
	}
	for (NSView *subview in view.subviews) {
		NSStatusBarButton *button = findStatusBarButton(subview);
		if (button != nil) {
			return button;
		}
	}
	return nil;
}

// The drawing handler runs under the menu bar's own appearance, which follows the wallpaper as well as the
// system theme, so the bell keeps the contrast a template image would have.
static void setAdaptiveTrayImage(const void *light, int lightLength, const void *dark, int darkLength) {
	NSImage *lightImage = [[NSImage alloc] initWithData:[NSData dataWithBytes:light length:lightLength]];
	NSImage *darkImage = [[NSImage alloc] initWithData:[NSData dataWithBytes:dark length:darkLength]];
	dispatch_async(dispatch_get_main_queue(), ^{
		CGFloat thickness = [[NSStatusBar systemStatusBar] thickness];
		NSImage *image = [NSImage imageWithSize:NSMakeSize(thickness, thickness) flipped:NO drawingHandler:^BOOL(NSRect rect) {
			NSAppearanceName name = [[NSAppearance currentDrawingAppearance]
				bestMatchFromAppearancesWithNames:@[NSAppearanceNameAqua, NSAppearanceNameDarkAqua]];
			[([name isEqualToString:NSAppearanceNameDarkAqua] ? darkImage : lightImage) drawInRect:rect];
			return YES;
		}];
		for (NSWindow *window in [NSApp windows]) {
			NSStatusBarButton *button = findStatusBarButton(window.contentView);
			if (button != nil) {
				button.image = image;
			}
		}
	});
}

static void focusWebView(void *window) {
	NSWindow *popover = (__bridge NSWindow *)window;
	dispatch_async(dispatch_get_main_queue(), ^{
		for (NSView *view in popover.contentView.subviews) {
			if ([view isKindOfClass:[WKWebView class]]) {
				[popover makeFirstResponder:view];
			}
		}
	});
}
*/
import "C"

import (
	"strconv"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/pantafive/gitika/i18n"
)

// A window that opens without a first responder gets one from AppKit as if Tab was pressed, and WebKit then puts the
// keyboard ring on the first button of the page; the page itself takes the focus before that.
func focusPage(popover *application.WebviewWindow) {
	popover.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		if window := popover.NativeWindow(); window != nil {
			C.focusWebView(window)
		}
	})
}

// A template image can only be one colour, and the tongue is pink; Wails has no handle on the menu bar's
// appearance, so the icon is swapped natively once the status item exists.
func setTrayIcon(app *application.App, systemTray *application.SystemTray, icons TrayIcons) {
	systemTray.SetTemplateIcon(icons.LightTheme)
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		C.setAdaptiveTrayImage(
			unsafe.Pointer(&icons.LightTheme[0]), C.int(len(icons.LightTheme)),
			unsafe.Pointer(&icons.DarkTheme[0]), C.int(len(icons.DarkTheme)),
		)
	})
}

func setTrayCount(systemTray *application.SystemTray, _ TrayIcons, _ i18n.Language, needsYou int) {
	label := ""
	if needsYou > 0 {
		label = strconv.Itoa(needsYou)
	}
	systemTray.SetLabel(label)
	systemTray.SetTooltip("Gitika")
}
