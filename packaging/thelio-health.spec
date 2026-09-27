# Upstream binary RPM, not a Fedora distribution source-package submission.
# Preserve the canonical Go executable byte-for-byte (including its Go build ID).
%global debug_package %{nil}
%global __strip /bin/true
%global _build_id_links none
%global use_source_date_epoch_as_buildtime 1
%global build_mtime_policy clamp_to_source_date_epoch

Name:           thelio-health
Version:        %{release_version}
Release:        1
Summary:        Read-only workstation health dashboard and CLI
License:        MIT AND Apache-2.0 AND BSD-3-Clause
Source0:        thelio-health_%{version}_linux_amd64.tar.gz
ExclusiveArch:  x86_64

%description
Read-only local health diagnostics with text, JSON and interactive terminal
output. Missing optional diagnostic commands produce partial coverage.
No services, privilege helpers or automatic repairs are installed.

%prep
%setup -q -c

%build
# The canonical scripts/build executable is supplied by the release archive.

%install
install -Dm755 thelio-health %{buildroot}%{_bindir}/thelio-health

%check
./thelio-health --version

%files
%{_bindir}/thelio-health
%license LICENSE THIRD_PARTY_LICENSES
%doc README.md BUILD-INFO.txt

%changelog
* Sun Sep 27 2026 thelio-health contributors - 0.1.0-1
- Initial upstream Fedora x86_64 package.
