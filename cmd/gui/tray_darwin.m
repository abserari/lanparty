//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#include <dispatch/dispatch.h>

extern void lpDarwinTrayAction(int action);

@interface LPTrayTarget : NSObject
- (void)onShow:(id)sender;
- (void)onCopy:(id)sender;
- (void)onMute:(id)sender;
- (void)onDeafen:(id)sender;
- (void)onQuit:(id)sender;
@end

@implementation LPTrayTarget
- (void)onShow:(id)sender   { (void)sender; lpDarwinTrayAction(1); }
- (void)onCopy:(id)sender   { (void)sender; lpDarwinTrayAction(2); }
- (void)onMute:(id)sender   { (void)sender; lpDarwinTrayAction(3); }
- (void)onDeafen:(id)sender { (void)sender; lpDarwinTrayAction(4); }
- (void)onQuit:(id)sender   { (void)sender; lpDarwinTrayAction(5); }
@end

static NSStatusItem *gStatusItem = nil;
static LPTrayTarget *gTarget = nil;
static NSMenuItem *gItemStatus = nil;
static NSMenuItem *gItemShow = nil;
static NSMenuItem *gItemCopy = nil;
static NSMenuItem *gItemMute = nil;
static NSMenuItem *gItemDeafen = nil;
static NSMenuItem *gItemQuit = nil;

static NSString *lpNSString(const char *s) {
    if (s == NULL) {
        return @"";
    }
    NSString *res = [NSString stringWithUTF8String:s];
    return res != nil ? res : @"";
}

static void lpApplyMenuState(
    NSString *tooltip,
    NSString *statusLabel,
    NSString *showLabel,
    NSString *copyLabel, BOOL copyEnabled,
    NSString *muteLabel, BOOL muteEnabled,
    NSString *deafenLabel, BOOL deafenEnabled,
    NSString *quitLabel
) {
    if (gStatusItem != nil && gStatusItem.button != nil) {
        gStatusItem.button.toolTip = tooltip;
    }
    if (gItemStatus != nil) {
        gItemStatus.title = statusLabel;
        gItemStatus.enabled = NO;
    }
    if (gItemShow != nil) {
        gItemShow.title = showLabel;
        gItemShow.enabled = YES;
    }
    if (gItemCopy != nil) {
        gItemCopy.title = copyLabel;
        gItemCopy.enabled = copyEnabled;
    }
    if (gItemMute != nil) {
        gItemMute.title = muteLabel;
        gItemMute.enabled = muteEnabled;
    }
    if (gItemDeafen != nil) {
        gItemDeafen.title = deafenLabel;
        gItemDeafen.enabled = deafenEnabled;
    }
    if (gItemQuit != nil) {
        gItemQuit.title = quitLabel;
        gItemQuit.enabled = YES;
    }
}

void lpDarwinTrayStart(
    const void *iconBytes, int iconLen,
    const char *tooltip,
    const char *statusLabel,
    const char *showLabel,
    const char *copyLabel, int copyEnabled,
    const char *muteLabel, int muteEnabled,
    const char *deafenLabel, int deafenEnabled,
    const char *quitLabel
) {
    @autoreleasepool {
        // Copy all C inputs synchronously before dispatching onto the main queue.
        NSData *iconData = (iconBytes != NULL && iconLen > 0)
            ? [NSData dataWithBytes:iconBytes length:(NSUInteger)iconLen]
            : nil;
        NSString *nsTooltip = lpNSString(tooltip);
        NSString *nsStatus = lpNSString(statusLabel);
        NSString *nsShow = lpNSString(showLabel);
        NSString *nsCopy = lpNSString(copyLabel);
        NSString *nsMute = lpNSString(muteLabel);
        NSString *nsDeaf = lpNSString(deafenLabel);
        NSString *nsQuit = lpNSString(quitLabel);
        BOOL bCopy = copyEnabled != 0;
        BOOL bMute = muteEnabled != 0;
        BOOL bDeaf = deafenEnabled != 0;

        dispatch_async(dispatch_get_main_queue(), ^{
            if (gStatusItem != nil) {
                lpApplyMenuState(nsTooltip, nsStatus, nsShow, nsCopy, bCopy, nsMute, bMute, nsDeaf, bDeaf, nsQuit);
                return;
            }
            gTarget = [[LPTrayTarget alloc] init];
            gStatusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
            if (gStatusItem.button != nil) {
                if (iconData != nil) {
                    NSImage *img = [[NSImage alloc] initWithData:iconData];
                    if (img != nil) {
                        [img setSize:NSMakeSize(18, 18)];
                        gStatusItem.button.image = img;
                    }
                } else {
                    gStatusItem.button.title = @"LP";
                }
                gStatusItem.button.toolTip = nsTooltip;
            }

            NSMenu *menu = [[NSMenu alloc] initWithTitle:@"LANParty"];
            [menu setAutoenablesItems:NO];

            gItemStatus = [[NSMenuItem alloc] initWithTitle:nsStatus action:nil keyEquivalent:@""];
            gItemStatus.enabled = NO;
            [menu addItem:gItemStatus];
            [menu addItem:[NSMenuItem separatorItem]];

            gItemShow = [[NSMenuItem alloc] initWithTitle:nsShow action:@selector(onShow:) keyEquivalent:@""];
            gItemShow.target = gTarget;
            [menu addItem:gItemShow];

            gItemCopy = [[NSMenuItem alloc] initWithTitle:nsCopy action:@selector(onCopy:) keyEquivalent:@""];
            gItemCopy.target = gTarget;
            [menu addItem:gItemCopy];

            [menu addItem:[NSMenuItem separatorItem]];

            gItemMute = [[NSMenuItem alloc] initWithTitle:nsMute action:@selector(onMute:) keyEquivalent:@""];
            gItemMute.target = gTarget;
            [menu addItem:gItemMute];

            gItemDeafen = [[NSMenuItem alloc] initWithTitle:nsDeaf action:@selector(onDeafen:) keyEquivalent:@""];
            gItemDeafen.target = gTarget;
            [menu addItem:gItemDeafen];

            [menu addItem:[NSMenuItem separatorItem]];

            gItemQuit = [[NSMenuItem alloc] initWithTitle:nsQuit action:@selector(onQuit:) keyEquivalent:@""];
            gItemQuit.target = gTarget;
            [menu addItem:gItemQuit];

            gStatusItem.menu = menu;
            lpApplyMenuState(nsTooltip, nsStatus, nsShow, nsCopy, bCopy, nsMute, bMute, nsDeaf, bDeaf, nsQuit);
        });
    }
}

void lpDarwinTrayUpdate(
    const char *tooltip,
    const char *statusLabel,
    const char *showLabel,
    const char *copyLabel, int copyEnabled,
    const char *muteLabel, int muteEnabled,
    const char *deafenLabel, int deafenEnabled,
    const char *quitLabel
) {
    @autoreleasepool {
        NSString *nsTooltip = lpNSString(tooltip);
        NSString *nsStatus = lpNSString(statusLabel);
        NSString *nsShow = lpNSString(showLabel);
        NSString *nsCopy = lpNSString(copyLabel);
        NSString *nsMute = lpNSString(muteLabel);
        NSString *nsDeaf = lpNSString(deafenLabel);
        NSString *nsQuit = lpNSString(quitLabel);
        BOOL bCopy = copyEnabled != 0;
        BOOL bMute = muteEnabled != 0;
        BOOL bDeaf = deafenEnabled != 0;

        dispatch_async(dispatch_get_main_queue(), ^{
            lpApplyMenuState(nsTooltip, nsStatus, nsShow, nsCopy, bCopy, nsMute, bMute, nsDeaf, bDeaf, nsQuit);
        });
    }
}

void lpDarwinTrayStop(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gStatusItem != nil) {
            [[NSStatusBar systemStatusBar] removeStatusItem:gStatusItem];
            gStatusItem = nil;
        }
        gTarget = nil;
        gItemStatus = nil;
        gItemShow = nil;
        gItemCopy = nil;
        gItemMute = nil;
        gItemDeafen = nil;
        gItemQuit = nil;
    });
}

void lpDarwinActivateApp(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp activateIgnoringOtherApps:YES];
    });
}
