//go:build darwin && cgo

#import <LocalAuthentication/LocalAuthentication.h>
#import <Security/Security.h>

// Never wait for a system dialog while Mica owns the terminal. A locked
// keychain or a changed application signature leaves manual entry available.
static NSMutableDictionary *query(const char *base) {
    LAContext *context = [[LAContext alloc] init];
    context.interactionNotAllowed = YES;
    NSMutableDictionary *item = [NSMutableDictionary dictionaryWithDictionary:@{
        (id)kSecClass: (id)kSecClassGenericPassword,
        (id)kSecAttrService: @"com.micamesh.controller",
        (id)kSecAttrAccount: [NSString stringWithUTF8String:base],
        (id)kSecUseAuthenticationContext: context,
    }];
    [context release];
    return item;
}

int micaAddKey(const char *base, const char *key) {
    @autoreleasepool {
        NSMutableDictionary *item = query(base);
        item[(id)kSecAttrLabel] = [@"Mica Mesh · " stringByAppendingString:item[(id)kSecAttrAccount]];
        item[(id)kSecValueData] = [NSData dataWithBytes:key length:strlen(key)];
        return SecItemAdd((CFDictionaryRef)item, NULL);
    }
}

int micaReadKey(const char *base, char *out, int limit) {
    @autoreleasepool {
        NSMutableDictionary *item = query(base);
        item[(id)kSecReturnData] = @YES;
        CFTypeRef result = NULL;
        OSStatus status = SecItemCopyMatching((CFDictionaryRef)item, &result);
        if (status != errSecSuccess) return status;
        NSData *data = (NSData *)result;
        if (data.length > 0 && data.length <= limit) {
            [data getBytes:out length:data.length];
        } else {
            status = errSecDecode;
        }
        CFRelease(result);
        return status;
    }
}

int micaDeleteKey(const char *base) {
    @autoreleasepool {
        return SecItemDelete((CFDictionaryRef)query(base));
    }
}
