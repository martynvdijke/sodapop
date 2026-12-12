import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:package_info_plus/package_info_plus.dart';
import 'package:sodapop/src/widgets/version_label.dart';

void main() {
  testWidgets('shows the installed version and build number', (tester) async {
    PackageInfo.setMockInitialValues(
      appName: 'Sodapop',
      packageName: 'xyz.vandijke.sodapop',
      version: '1.38.0',
      buildNumber: '712',
      buildSignature: '',
    );

    await tester.pumpWidget(
      const MaterialApp(home: Scaffold(body: VersionLabel())),
    );
    await tester.pumpAndSettle();

    expect(find.text('Version 1.38.0 (712)'), findsOneWidget);
  });
}
