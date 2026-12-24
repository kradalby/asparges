module Form exposing
    ( Form
    , afterSave
    , decoder
    , empty
    , errorsFor
    , fieldId
    , fromEvent
    , madeFrom
    , mapRefs
    , move
    , rebasePhotos
    , ref
    , refTo
    , refsOf
    , removeAt
    , resolve
    , setAt
    , summaryLimit
    , takePhotos
    , takeRefs
    , toInput
    , withVersions
    )

{-| The event form's state and its rules: what is sent, which control a
server error belongs to. Kept apart from the view so the rules are tested.
-}

import Api exposing (Event, EventInput, Photo, PhotoRef, Problem)
import Json.Decode as D exposing (Decoder)
import Text


{-| Everything the user can change, and nothing else, so two forms are equal
exactly when there is nothing to save.
-}
type alias Form =
    { slug : String
    , title : String
    , summary : String
    , body : String
    , start : String
    , startTime : String
    , end : String
    , endTime : String
    , extraDates : List String
    , priceText : String
    , ticketUrl : String
    , showInMenu : Bool
    , menuLabel : String
    , cancelled : Bool
    , mainPhoto : Maybe PhotoRef
    , extraPhotos : List PhotoRef
    , poster : Maybe PhotoRef
    }


empty : Form
empty =
    { slug = ""
    , title = ""
    , summary = ""
    , body = ""
    , start = ""
    , startTime = ""
    , end = ""
    , endTime = ""
    , extraDates = []
    , priceText = ""
    , ticketUrl = ""
    , showInMenu = False
    , menuLabel = ""
    , cancelled = False
    , mainPhoto = Nothing
    , extraPhotos = []
    , poster = Nothing
    }


{-| An address that follows the title is an empty field: she has not
chosen one, and sending it empty keeps it following.
-}
fromEvent : Event -> Form
fromEvent e =
    { slug =
        if e.slugFromTitle && not e.slugFrozen then
            ""

        else
            e.slug
    , title = e.title
    , summary = e.summary
    , body = e.body
    , start = e.start
    , startTime = e.startTime
    , end = e.end
    , endTime = e.endTime
    , extraDates = e.extraDates
    , priceText = e.priceText
    , ticketUrl = e.ticketUrl
    , showInMenu = e.showInMenu
    , menuLabel = e.menuLabel
    , cancelled = e.cancelled
    , mainPhoto = Maybe.map ref e.mainPhoto
    , extraPhotos = List.map ref e.extraPhotos
    , poster = Maybe.map ref e.poster
    }


ref : Photo -> PhotoRef
ref p =
    { id = p.id, alt = p.alt, caption = p.caption, photographerId = Maybe.map .id p.photographer, version = p.version }


{-| The form's photos at the versions given, their words kept: what she
wrote is hers, but it now answers to the photo as stored.
-}
withVersions : List Photo -> Form -> Form
withVersions photos =
    mapRefs
        (\r ->
            case List.filter (\p -> p.id == r.id) photos of
                p :: _ ->
                    { r | version = p.version }

                [] ->
                    r
        )


{-| The form's photos with the description, caption and photographer of the
given photos, as stored.
-}
takePhotos : List Photo -> Form -> Form
takePhotos photos =
    takeRefs (List.map ref photos)


{-| The form's photos as the first of refs with their id has them.
-}
takeRefs : List PhotoRef -> Form -> Form
takeRefs refs =
    mapRefs (\r -> find r.id refs |> Maybe.withDefault r)


{-| What her photo words are made from (see toInput), with photos that just
came, as stored or as uploaded, ahead of what they had before.
-}
madeFrom : List Photo -> List PhotoRef -> List PhotoRef
madeFrom photos before =
    List.map ref photos ++ List.filter (\r -> not (List.any (\p -> p.id == r.id) photos)) before


{-| The form's reference to the photo with id, if it has one.
-}
refTo : Int -> Form -> Maybe PhotoRef
refTo id f =
    find id (refsOf f)


refsOf : Form -> List PhotoRef
refsOf f =
    List.filterMap identity [ f.mainPhoto, f.poster ] ++ f.extraPhotos


find : Int -> List PhotoRef -> Maybe PhotoRef
find id =
    List.filter (\r -> r.id == id) >> List.head


words : PhotoRef -> ( String, String, Maybe Int )
words r =
    ( r.alt, r.caption, r.photographerId )


mapRefs : (PhotoRef -> PhotoRef) -> Form -> Form
mapRefs f form =
    { form | mainPhoto = Maybe.map f form.mainPhoto, extraPhotos = List.map f form.extraPhotos, poster = Maybe.map f form.poster }


{-| The request body. A date row left empty is an unused "add a date" click,
not an invalid date, so it is not sent. A photo whose words are still those
in from (see madeFrom) goes by id alone: words she did not change are never
written, so someone else's change to them is never put to her.
-}
toInput : Int -> List PhotoRef -> Form -> EventInput
toInput version from f =
    let
        photo r =
            if Maybe.map words (find r.id from) == Just (words r) then
                Api.ById r.id

            else
                Api.WithWords r
    in
    { version = version
    , slug = f.slug
    , title = f.title
    , summary = f.summary
    , body = f.body
    , start = f.start
    , startTime = f.startTime
    , end = f.end
    , endTime = f.endTime
    , extraDates = List.filter (not << String.isEmpty) f.extraDates
    , priceText = f.priceText
    , ticketUrl = f.ticketUrl
    , showInMenu = f.showInMenu
    , menuLabel =
        if f.showInMenu then
            f.menuLabel

        else
            ""
    , cancelled = f.cancelled
    , mainPhoto = Maybe.map photo f.mainPhoto
    , extraPhotos = List.map photo f.extraPhotos
    , poster = Maybe.map photo f.poster
    }


{-| The form from a request body (see toInput). A photo sent by id alone
has no words until resolve; version 0 marks it, as stored ones start at 1.
-}
decoder : Decoder Form
decoder =
    let
        photo =
            D.oneOf
                [ D.map5 PhotoRef
                    (D.field "id" D.int)
                    (D.field "alt" D.string)
                    (D.field "caption" D.string)
                    (D.field "photographerId" (D.nullable D.int))
                    (D.field "version" D.int)
                , D.map (\id -> PhotoRef id "" "" Nothing 0) (D.field "id" D.int)
                ]
    in
    D.succeed Form
        |> Api.field "slug" D.string
        |> Api.field "title" D.string
        |> Api.field "summary" D.string
        |> Api.field "body" D.string
        |> Api.field "start" D.string
        |> Api.field "startTime" D.string
        |> Api.field "end" D.string
        |> Api.field "endTime" D.string
        |> Api.field "extraDates" (D.list D.string)
        |> Api.field "priceText" D.string
        |> Api.field "ticketUrl" D.string
        |> Api.field "showInMenu" D.bool
        |> Api.field "menuLabel" D.string
        |> Api.field "cancelled" D.bool
        |> Api.field "mainPhoto" (D.nullable photo)
        |> Api.field "extraPhotos" (D.list photo)
        |> Api.field "poster" (D.nullable photo)


{-| A decoded form among the photos there are now: a photo without words of
its own takes the known ones, and one that is not known is gone.
-}
resolve : List PhotoRef -> Form -> Form
resolve known form =
    let
        photo r =
            find r.id known
                |> Maybe.map
                    (\k ->
                        if r.version == 0 || words r == words k then
                            k

                        else
                            r
                    )
    in
    { form
        | mainPhoto = Maybe.andThen photo form.mainPhoto
        , extraPhotos = List.filterMap photo form.extraPhotos
        , poster = Maybe.andThen photo form.poster
    }


{-| Advice, not a rule: the short text shows in search results, which cut
it about here.
-}
summaryLimit : Int
summaryLimit =
    160


{-| The id of the control a server error belongs to, if the form has one.
-}
fieldId : Problem -> Maybe String
fieldId p =
    case ( p.field, p.photoId, p.code ) of
        ( Just "mainPhoto", Just id, "alt_required" ) ->
            Just ("alt-" ++ String.fromInt id)

        ( Just "extraPhotos", Just id, "alt_required" ) ->
            Just ("alt-" ++ String.fromInt id)

        ( Just "poster", Just id, "alt_required" ) ->
            Just ("alt-" ++ String.fromInt id)

        ( Just f, _, _ ) ->
            case f of
                "title" ->
                    Just "tittel"

                "slug" ->
                    Just "adresse"

                "start" ->
                    Just "dato"

                "startTime" ->
                    Just "klokken"

                "end" ->
                    Just "siste-dag"

                "endTime" ->
                    Just "slutter"

                "extraDates" ->
                    Just "flere-datoer"

                "summary" ->
                    Just "kort-tekst"

                "body" ->
                    Just "hele-teksten"

                "priceText" ->
                    Just "pris"

                "ticketUrl" ->
                    Just "billettlenke"

                "menuLabel" ->
                    Just "menynavn"

                "mainPhoto" ->
                    Just "hovedbilde"

                "extraPhotos" ->
                    Just "flere-bilder"

                "poster" ->
                    Just "plakat"

                _ ->
                    Nothing

        _ ->
            Nothing


{-| The messages for one control.
-}
errorsFor : String -> List Problem -> List String
errorsFor id =
    List.filter (\p -> fieldId p == Just id) >> List.map Text.problem


{-| The form after a save answered with stored. If nothing was typed while
the request was out, the form becomes what the server stored. Otherwise the
newer typing is kept, and only the address as stored (trimmed, or empty
while it follows the title) and the photos as rebasePhotos says are taken
over, so no keystroke is lost.
-}
afterSave : { sent : Form, current : Form, stored : Form } -> Form
afterSave { sent, current, stored } =
    let
        versioned =
            rebasePhotos { base = sent, stored = stored } current
    in
    if current == sent then
        stored

    else if current.slug == sent.slug then
        { versioned | slug = stored.slug }

    else
        versioned


{-| Her photos over stored ones, where base is what her words were made
from. A photo whose words are still base's takes stored's, someone else's
change included. One she changed keeps her words, and moves to stored's
version only while stored still has base's words and base is at hers: after
a keep mine, base is theirs, not what her words were made from. Otherwise
her save meets the other change as a conflict instead of writing over it.
-}
rebasePhotos : { base : Form, stored : Form } -> Form -> Form
rebasePhotos { base, stored } =
    mapRefs
        (\r ->
            case ( find r.id (refsOf base), find r.id (refsOf stored) ) of
                ( Just b, Just s ) ->
                    if words r == words b then
                        s

                    else if words s == words b && b.version == r.version then
                        { r | version = s.version }

                    else
                        r

                _ ->
                    r
        )



-- LIST EDITING


setAt : Int -> a -> List a -> List a
setAt i x =
    List.indexedMap
        (\j y ->
            if i == j then
                x

            else
                y
        )


removeAt : Int -> List a -> List a
removeAt i xs =
    List.take i xs ++ List.drop (i + 1) xs


{-| Moves the item at i by delta places; a move past either end is
ignored.
-}
move : Int -> Int -> List a -> List a
move i delta xs =
    let
        j =
            i + delta
    in
    case ( List.drop i xs |> List.head, List.drop j xs |> List.head ) of
        ( Just a, Just b ) ->
            if j < 0 then
                xs

            else
                xs |> setAt i b |> setAt j a

        _ ->
            xs
