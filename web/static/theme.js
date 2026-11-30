// Applies the saved theme before the page paints.
(function () {
    try {
        var t = localStorage.getItem('moread-theme');
        if (t === 'light' || t === 'dark' || t === 'golded') document.documentElement.setAttribute('data-theme', t);
    } catch (e) { /* storage unavailable: follow the system */ }
})();
